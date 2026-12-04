package main

import (
	"bytes"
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

// launcherEvents reads the launcher events written to b.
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
		if l.Name != "potato: friend abc1234567" || l.Address != "127.0.0.1:6969" {
			t.Errorf("entry: %+v", l)
		}
		if strings.ContainsAny(line, `\/`) {
			t.Errorf("a path in %s", line)
		}
		got = append(got, strings.TrimSuffix(l.State+"/"+l.Reason, "/"))
	}
	return got
}

// Each outcome reaches a program as a launcher event, as people read it on
// stdout.
func TestSetupLauncherEvents(t *testing.T) {
	var open atomic.Bool
	fakeLauncher(t, &open)
	run := func(ctx func() (wait <-chan struct{}), b *bytes.Buffer) []string {
		if w := ctx(); w != nil {
			select {
			case <-w:
			case <-time.After(5 * time.Second):
				t.Fatal("the background wait didn't finish")
			}
		}
		return launcherEvents(t, b)
	}
	setup := func(spec string, b *bytes.Buffer) func() <-chan struct{} {
		return func() <-chan struct{} {
			_, w := setupLauncher(t.Context(), io.Discard, newEvents(b), spec, "abc1234567", backend)
			return w
		}
	}
	check := func(name string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}

	var b bytes.Buffer
	check("off", run(setup("off", &b), &b), "manual/off")
	b.Reset()
	check("no such folder", run(setup(t.TempDir(), &b), &b), "manual/error")
	b.Reset()
	dir, settings := sptFolder(t)
	os.WriteFile(settings, []byte("{broken"), 0o600)
	check("broken settings", run(setup(dir, &b), &b), "manual/error")

	if !launcher.CanDetectRunning {
		return // the rest needs to see whether the launcher is open
	}
	dir, _ = sptFolder(t)
	b.Reset()
	check("added", run(setup(dir, &b), &b), "added")
	b.Reset()
	check("again", run(setup(dir, &b), &b), "present")
	b.Reset()
	other := netip.MustParseAddrPort("127.0.0.1:7000")
	_, _ = setupLauncher(t.Context(), io.Discard, newEvents(&b), dir, "abc1234567", other)
	b.Reset()
	check("moved back", run(setup(dir, &b), &b), "updated")

	// The launcher is open: waiting, then added once it closes.
	dir, _ = sptFolder(t)
	open.Store(true)
	b.Reset()
	ev := newEvents(&b)
	_, w := setupLauncher(t.Context(), io.Discard, ev, dir, "abc1234567", backend)
	open.Store(false)
	check("open launcher", run(func() <-chan struct{} { return w }, &b), "waiting", "added")
}
