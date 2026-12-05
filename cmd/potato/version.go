package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/compat"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// version is set at build time by the release and CI workflows
// (-ldflags "-X main.version=..."). Local builds leave it empty.
var version string

// buildVersion is the version to report: the stamped one, or for local
// builds "dev" plus the commit Go recorded, if any.
func buildVersion() string { return compat.BuildVersion(version) }

// eventSchema is the schema of the event stream (-events json, see
// internal/stream).
const eventSchema = stream.Schema

// runVersion is `potato version`. With -json it is the capabilities query
// the companion runs before starting anything: it has no side effects.
func runVersion(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the build, catalog revision and schemas as JSON, for programs")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("version: unexpected argument %q", fs.Arg(0))
	}
	if *asJSON {
		return writeJSON(out, compat.Info{
			Schema: compat.Schema, Build: buildVersion(), Catalog: apps.Revision(),
			Lists: listSchema, Events: eventSchema, Features: compat.Features,
		})
	}
	_, err := fmt.Fprintln(out, "potato "+buildVersion())
	return err
}
