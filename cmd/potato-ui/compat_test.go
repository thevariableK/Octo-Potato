package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/compat"
)

// TestHelperVersion stands in for `potato version -json`: it prints
// POTATO_UI_VERSION_OUT.
func TestHelperVersion(t *testing.T) {
	out, ok := os.LookupEnv("POTATO_UI_VERSION_OUT")
	if !ok {
		t.Skip("only runs as a child of the compatibility tests")
	}
	fmt.Print(out)
	os.Exit(0)
}

func versionOut(t *testing.T, info compat.Info) string {
	t.Helper()
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func helperRunner() *CLIProcessRunner {
	return &CLIProcessRunner{Path: os.Args[0], prefix: []string{"-test.run=^TestHelperVersion$", "--"}}
}

func matching() compat.Info {
	return compat.Info{Schema: compat.Schema, Build: "v-cli", Catalog: apps.Revision(), Lists: 1, Events: eventsWanted}
}

func TestCompatCheckAcceptsAMatchingCLI(t *testing.T) {
	t.Setenv("POTATO_UI_VERSION_OUT", versionOut(t, matching()))
	r := helperRunner()
	if err := r.compat.ensure(context.Background(), r.Path, r.prefix); err != nil {
		t.Fatal(err)
	}
	// The same unchanged executable isn't asked again.
	t.Setenv("POTATO_UI_VERSION_OUT", "potato v0.1.0\n")
	if err := r.compat.ensure(context.Background(), r.Path, r.prefix); err != nil {
		t.Fatalf("checked again: %v", err)
	}
	// A different file is.
	r.compat.size++
	if err := r.compat.ensure(context.Background(), r.Path, r.prefix); err == nil {
		t.Fatal("a changed executable wasn't checked again")
	}
}

func TestCompatCheckRefusals(t *testing.T) {
	newer := matching()
	newer.Schema = compat.Schema + 1
	otherCatalog := matching()
	otherCatalog.Catalog = "000000000000"
	for _, c := range []struct {
		name, out, says string
	}{
		{"old CLI", "potato v0.1.0\n", "Update potato.exe"},
		{"newer CLI", versionOut(t, newer), "Update this window"},
		{"other catalog", versionOut(t, otherCatalog), "same release"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("POTATO_UI_VERSION_OUT", c.out)
			r := helperRunner()
			_, err := r.StartHost(context.Background(), func(string) {})
			if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "doesn't match this window") {
				t.Fatalf("err = %v", err)
			}
			if _, err := r.StartJoin(context.Background(), "tcabc", func(string) {}); err == nil {
				t.Fatal("join started with a mismatched CLI")
			}
		})
	}
}

func TestCompatCheckMissingCLI(t *testing.T) {
	r := &CLIProcessRunner{Path: os.Args[0] + "-missing"}
	if _, err := r.StartHost(context.Background(), func(string) {}); err == nil || !strings.Contains(err.Error(), "couldn't check") {
		t.Fatalf("err = %v", err)
	}
}
