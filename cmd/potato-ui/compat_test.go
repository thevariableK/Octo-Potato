package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/compat"
)

// TestHelperVersion stands in for `potato version -json`: it prints
// POTATO_UI_VERSION_OUT. Asked for `shares`, it answers as helperShares.
func TestHelperVersion(t *testing.T) {
	out, ok := os.LookupEnv("POTATO_UI_VERSION_OUT")
	if !ok {
		t.Skip("only runs as a child of the compatibility tests")
	}
	if slices.Contains(os.Args, "shares") || slices.Contains(os.Args, "share") {
		helperShares()
	}
	if d, err := time.ParseDuration(os.Getenv("POTATO_UI_VERSION_SLEEP")); err == nil {
		time.Sleep(d)
	}
	fmt.Print(out)
	code, _ := strconv.Atoi(os.Getenv("POTATO_UI_VERSION_EXIT"))
	os.Exit(code)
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
	return compat.Info{Schema: compat.Schema, Build: "v-cli", Catalog: apps.Revision(), Lists: 1, Events: eventsWanted, Features: compat.Features}
}

// A CLI from before -create-only passes the check, but creating a share
// through it is refused up front, naming the program to update: it would
// stop at the flag, with only its usage to show.
func TestCreateOnlyNeedsTheFeature(t *testing.T) {
	old := matching()
	old.Features = nil
	t.Setenv("POTATO_UI_VERSION_OUT", versionOut(t, old))
	r := helperRunner()
	_, err := r.StartHost(context.Background(), HostOptions{Share: "tv", App: "jellyfin", CreateOnly: true}, Output{Line: func(string) {}, Event: func(any) {}})
	if err == nil || !strings.Contains(err.Error(), "can't create a new share") || !strings.Contains(err.Error(), "to this window's release") {
		t.Fatalf("err = %v", err)
	}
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
		{"old CLI", "potato v0.1.0\n", "to this window's release"},
		{"newer CLI", versionOut(t, newer), "Update this window"},
		{"other catalog", versionOut(t, otherCatalog), "same release"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("POTATO_UI_VERSION_OUT", c.out)
			r := helperRunner()
			_, err := r.StartHost(context.Background(), HostOptions{}, Output{Line: func(string) {}, Event: func(any) {}})
			if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "doesn't match this window") {
				t.Fatalf("err = %v", err)
			}
			if _, err := r.StartJoin(context.Background(), "tcabc", Output{Line: func(string) {}, Event: func(any) {}}); err == nil {
				t.Fatal("join started with a mismatched CLI")
			}
		})
	}
}

func TestCompatCheckMissingCLI(t *testing.T) {
	r := &CLIProcessRunner{Path: os.Args[0] + "-missing"}
	_, err := r.StartHost(context.Background(), HostOptions{}, Output{Line: func(string) {}, Event: func(any) {}})
	if err == nil || !strings.Contains(err.Error(), "couldn't check") {
		t.Fatalf("err = %v", err)
	}
	// The message lands in the visible log: no folder in it.
	if strings.Contains(err.Error(), filepath.Dir(os.Args[0])) {
		t.Errorf("the folder leaked: %v", err)
	}
}

// A CLI that fails or hangs isn't called old: updating it wouldn't help.
func TestCompatCheckFailingCLI(t *testing.T) {
	check := func(t *testing.T) error {
		t.Helper()
		r := helperRunner()
		_, err := r.StartHost(context.Background(), HostOptions{}, Output{Line: func(string) {}, Event: func(any) {}})
		if err == nil {
			t.Fatal("started")
		}
		return err
	}
	t.Run("exits 1", func(t *testing.T) {
		t.Setenv("POTATO_UI_VERSION_OUT", "")
		t.Setenv("POTATO_UI_VERSION_EXIT", "1")
		if err := check(t); !strings.Contains(err.Error(), "it failed") || strings.Contains(err.Error(), "Update") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("hangs", func(t *testing.T) {
		old := capsTimeout
		capsTimeout = 300 * time.Millisecond
		t.Cleanup(func() { capsTimeout = old })
		t.Setenv("POTATO_UI_VERSION_OUT", versionOut(t, matching()))
		t.Setenv("POTATO_UI_VERSION_SLEEP", "5s")
		if err := check(t); !strings.Contains(err.Error(), "didn't answer") || strings.Contains(err.Error(), "Update") {
			t.Errorf("err = %v", err)
		}
	})
	// A CLI from before `potato version` prints usage to stderr and exits 2.
	t.Run("predates version", func(t *testing.T) {
		t.Setenv("POTATO_UI_VERSION_OUT", "")
		t.Setenv("POTATO_UI_VERSION_EXIT", "2")
		if err := check(t); !strings.Contains(err.Error(), "Update ") || !strings.Contains(err.Error(), "to this window's release") {
			t.Errorf("err = %v", err)
		}
	})
}

// A start that is stopped while the check runs reports the stop.
func TestCompatCheckStopped(t *testing.T) {
	t.Setenv("POTATO_UI_VERSION_OUT", versionOut(t, matching()))
	t.Setenv("POTATO_UI_VERSION_SLEEP", "5s")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	r := helperRunner()
	if _, err := r.StartHost(ctx, HostOptions{}, Output{Line: func(string) {}, Event: func(any) {}}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestCappedBuffer(t *testing.T) {
	var b cappedBuffer
	big := strings.Repeat("x", maxCapsOutput+10)
	if n, err := b.Write([]byte(big)); n != len(big) || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	b.Write([]byte("more"))
	if b.buf.Len() != maxCapsOutput {
		t.Errorf("kept %d bytes", b.buf.Len())
	}
}

func TestCappedBufferFromPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.WriteString("abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b := cappedBuffer{max: 3}
	n, err := io.Copy(&b, r)
	if err != nil || n != 6 || b.buf.String() != "abc" {
		t.Fatalf("copied %d bytes, kept %q: %v", n, b.buf.String(), err)
	}
}
