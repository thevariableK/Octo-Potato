package compat

import (
	"errors"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/apps"
)

func current() Info {
	return Info{Schema: Schema, Build: "v1", Catalog: apps.Revision(), Lists: 1}
}

func TestParse(t *testing.T) {
	// A CLI from before the query prints its version as text.
	for _, out := range []string{"potato v0.9.0\n", "", `{"build":"x"}`} {
		_, err := Parse([]byte(out))
		var m *Mismatch
		if !errors.As(err, &m) || !m.Older {
			t.Errorf("%q: %v", out, err)
		}
	}
	info, err := Parse([]byte(`{"schema":1,"build":"v1","catalog":"abc","lists":1,"events":0,"later":true}`))
	if err != nil || info.Build != "v1" || info.Catalog != "abc" || info.Lists != 1 {
		t.Errorf("%+v, %v", info, err)
	}
}

func TestCheck(t *testing.T) {
	if err := Check(current(), 0); err != nil {
		t.Fatalf("a matching CLI: %v", err)
	}
	newerSchema, newerEvents, olderEvents, otherCatalog, noCatalog := current(), current(), current(), current(), current()
	newerSchema.Schema = Schema + 1
	newerEvents.Events = 2
	olderEvents.Events = 0
	otherCatalog.Catalog = "000000000000"
	noCatalog.Catalog = ""
	for _, c := range []struct {
		name         string
		info         Info
		wanted       int
		older, newer bool
		says         string
	}{
		{"newer schema", newerSchema, 0, false, true, "newer format"},
		{"newer events", newerEvents, 1, false, true, "event schema 2"},
		{"older events", olderEvents, 1, true, false, "needs 1"},
		{"other catalog", otherCatalog, 0, false, false, "000000000000"},
		{"no catalog", noCatalog, 0, false, false, "none"},
	} {
		err := Check(c.info, c.wanted)
		var m *Mismatch
		if !errors.As(err, &m) || m.Older != c.older || m.Newer != c.newer || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v (%+v)", c.name, err, m)
		}
	}
}

func TestBuildVersion(t *testing.T) {
	if BuildVersion("v1.2.3") != "v1.2.3" {
		t.Error("stamped version not used")
	}
	if v := BuildVersion(""); !strings.HasPrefix(v, "dev") {
		t.Errorf("local build: %q", v)
	}
}
