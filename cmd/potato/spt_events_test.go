package main

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/launcher"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

const potatoEntry = "potato: friend abc1234567"

// launcherEvents reads the launcher events written to b as "state/reason
// name" (no reason for the states that have none).
func launcherEvents(t *testing.T, b *bytes.Buffer) []string {
	t.Helper()
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if line == "" {
			continue
		}
		ev, err := stream.Decode([]byte(line))
		l, ok := ev.(*stream.Launcher)
		if err != nil || !ok {
			t.Fatalf("not a launcher event: %s (%v)", line, err)
		}
		if l.Address != "127.0.0.1:6969" {
			t.Errorf("address: %+v", l)
		}
		// Neither the settings path nor any other file.
		if strings.ContainsAny(line, `\/`) {
			t.Errorf("a path in %s", line)
		}
		got = append(got, strings.TrimSuffix(l.State+"/"+l.Reason, "/")+" "+l.Name)
	}
	return got
}

// setupEvents runs setupLauncher for spec, waits for any background wait,
// and returns its launcher events.
func setupEvents(t *testing.T, ctx context.Context, spec string, after func()) []string {
	t.Helper()
	var b bytes.Buffer
	_, w := setupLauncher(ctx, io.Discard, newEvents(&b), spec, "abc1234567", backend)
	if after != nil {
		after()
	}
	if w != nil {
		select {
		case <-w:
		case <-time.After(5 * time.Second):
			t.Fatal("the background wait didn't finish")
		}
	}
	return launcherEvents(t, &b)
}

func wantEvents(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Errorf("%s: %q, want %q", name, got, want)
	}
}

// Each outcome reaches a program as a launcher event, as people read it on
// stdout.
func TestSetupLauncherEvents(t *testing.T) {
	var open atomic.Bool
	fakeLauncher(t, &open)
	ctx := t.Context()

	wantEvents(t, "off", setupEvents(t, ctx, "off", nil), "manual/off "+potatoEntry)
	wantEvents(t, "no such folder", setupEvents(t, ctx, t.TempDir(), nil), "manual/error "+potatoEntry)
	dir, settings := sptFolder(t)
	if err := os.WriteFile(settings, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, "broken settings", setupEvents(t, ctx, dir, nil), "manual/error "+potatoEntry)

	// A named folder is changed on every system (off Windows, with a
	// warning that the launcher must be closed).
	dir, settings = sptFolder(t)
	wantEvents(t, "added", setupEvents(t, ctx, dir, nil), "added "+potatoEntry)
	wantEvents(t, "again", setupEvents(t, ctx, dir, nil), "present "+potatoEntry)
	// The friend renamed it: the event names it as they will find it.
	b, _ := os.ReadFile(settings)
	if err := os.WriteFile(settings, bytes.Replace(b, []byte(potatoEntry), []byte("Bob's Fika"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, "renamed", setupEvents(t, ctx, dir, nil), "present Bob's Fika")
	other := netip.MustParseAddrPort("127.0.0.1:7000")
	setupLauncher(ctx, io.Discard, nil, dir, "abc1234567", other)
	wantEvents(t, "moved back", setupEvents(t, ctx, dir, nil), "updated Bob's Fika")

	// -spt auto finds nothing beside potato or in the working directory.
	t.Chdir(t.TempDir())
	wantEvents(t, "not found", setupEvents(t, ctx, "auto", nil), "manual/not-found "+potatoEntry)

	dir, _ = sptFolder(t)
	if !launcher.CanDetectRunning {
		// Found, but potato can't see whether the launcher is open.
		t.Chdir(dir)
		wantEvents(t, "undetectable", setupEvents(t, ctx, "auto", nil), "manual/undetectable "+potatoEntry)
		return
	}
	// The launcher is open: waiting, then added once it closes.
	open.Store(true)
	wantEvents(t, "open launcher", setupEvents(t, ctx, dir, func() { open.Store(false) }),
		"waiting "+potatoEntry, "added "+potatoEntry)

	// A join that ends while waiting adds nothing and says nothing more.
	dir, settings = sptFolder(t)
	open.Store(true)
	cctx, cancel := context.WithCancel(ctx)
	wantEvents(t, "join ended", setupEvents(t, cctx, dir, func() { cancel(); open.Store(false) }),
		"waiting "+potatoEntry)
	if got := readServers(t, settings); len(got) != 0 {
		t.Errorf("added after the join ended: %+v", got)
	}
}
