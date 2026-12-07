// Package compat lets the companion check, before it starts any host or
// join, that the potato CLI it runs works with it. `potato version -json`
// prints an Info; the companion parses it with Parse and refuses a CLI
// that Check rejects, naming which program to update.
package compat

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"

	"github.com/thevariableK/Octo-Potato/internal/apps"
)

// Schema is the version of Info. It changes only if a field is removed or
// redefined.
const Schema = 1

// Info is `potato version -json`.
type Info struct {
	Schema int `json:"schema"`
	// Build is the CLI's version (see BuildVersion).
	Build string `json:"build"`
	// Catalog is the CLI's app catalog revision (apps.Revision).
	Catalog string `json:"catalog"`
	// Lists is the schema of `potato apps -json` and `potato shares -json`.
	Lists int `json:"lists"`
	// Events is the highest event stream schema the CLI can emit with
	// -events json; 0 while it has none. Log lines stay the default, so a
	// program needs at least the schema it reads, not an exact match.
	Events int `json:"events"`
	// Features names abilities added since schema 1 that a program may
	// need, such as CreateOnly; nil from a CLI with none of them.
	Features []string `json:"features,omitempty"`
}

// CreateOnly is `potato host -create-only`: start a share only if it
// doesn't exist yet, deciding under the share's lock.
const CreateOnly = "create-only"

// SelfTest is `potato host -selftest` and `potato join -test` / `test` command.
const SelfTest = "selftest"

// Features is what this build's CLI reports in Info.Features.
var Features = []string{CreateOnly, SelfTest}

// Has reports whether the CLI described by cli has feature.
func (cli Info) Has(feature string) bool { return slices.Contains(cli.Features, feature) }

// Require reports a CLI without feature as too old for a program that
// needs it, saying what it can't do; nil if it has it.
func Require(cli Info, feature, what string) error {
	if cli.Has(feature) {
		return nil
	}
	return &Mismatch{Older: true, Reason: "it can't " + what}
}

// BuildVersion is a program's version: stamped, the one set at build time
// (-ldflags "-X main.version=..."); for a local build, "dev" plus the
// commit Go recorded, if any.
func BuildVersion(stamped string) string {
	if stamped != "" {
		return stamped
	}
	v := "dev"
	if bi, ok := debug.ReadBuildInfo(); ok {
		var rev, dirty string
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "-dirty"
				}
			}
		}
		if len(rev) > 12 {
			rev = rev[:12]
		}
		if rev != "" {
			v += " (" + rev + dirty + ")"
		}
	}
	return v
}

// Parse reads `potato version -json` output. A CLI from before this query
// prints plain text; Parse reports it as too old.
func Parse(out []byte) (Info, error) {
	var info Info
	if err := json.Unmarshal(out, &info); err != nil || info.Schema < 1 {
		return Info{}, &Mismatch{Older: true, Reason: "it doesn't report what it supports"}
	}
	return info, nil
}

// Mismatch is a CLI this program can't use. Older says the CLI is the one
// to update; otherwise it's this program, or both from one release.
type Mismatch struct {
	Older  bool
	Newer  bool
	Reason string
}

func (m *Mismatch) Error() string { return m.Reason }

// Check reports why this program can't use the CLI described by cli, or
// nil. eventsWanted is the event schema this program reads (0: log lines);
// a CLI that can also emit newer ones is fine.
func Check(cli Info, eventsWanted int) error {
	switch {
	case cli.Schema > Schema:
		return &Mismatch{Newer: true, Reason: fmt.Sprintf("it reports its abilities in a newer format (%d) than this program reads (%d)", cli.Schema, Schema)}
	case cli.Events < eventsWanted:
		return &Mismatch{Older: true, Reason: fmt.Sprintf("it speaks event schema %d; this program needs %d", cli.Events, eventsWanted)}
	case cli.Catalog == "" || cli.Catalog != apps.Revision():
		return &Mismatch{Reason: fmt.Sprintf("its app catalog (%s) isn't this program's (%s), so the two would disagree about what an invite means", orNone(cli.Catalog), orNone(apps.Revision()))}
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
