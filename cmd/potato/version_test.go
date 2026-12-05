package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/compat"
)

func TestVersionJSON(t *testing.T) {
	var out bytes.Buffer
	if err := runVersion([]string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	// The field names are a published contract (compat.Schema): pin them.
	var raw map[string]any
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatalf("%v:\n%s", err, out.String())
	}
	if got := keysOf(raw); got != "build,catalog,events,features,lists,schema" {
		t.Errorf("keys: %s", got)
	}
	info, err := compat.Parse(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if info.Schema != compat.Schema || info.Catalog != apps.Revision() || info.Lists != listSchema ||
		info.Events != eventSchema || info.Build != buildVersion() {
		t.Errorf("%+v", info)
	}
	// What this CLI reports passes the companion's check.
	if err := compat.Check(info, eventSchema); err != nil {
		t.Errorf("the CLI fails its own check: %v", err)
	}
	// The flags it reports are there: the companion passes them.
	if err := compat.Require(info, compat.CreateOnly, "create"); err != nil {
		t.Error(err)
	}

	out.Reset()
	if err := runVersion(nil, &out); err != nil || !strings.HasPrefix(out.String(), "potato ") {
		t.Errorf("plain: %q, %v", out.String(), err)
	}
	if err := runVersion([]string{"extra"}, &out); err == nil {
		t.Error("an extra argument was accepted")
	}
}
