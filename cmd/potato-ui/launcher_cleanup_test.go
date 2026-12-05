package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
)

type fakeCleaner struct {
	mu      sync.Mutex
	servers int
	found   bool
	err     error
	checks  int
	removes int
}

func (c *fakeCleaner) LauncherServers(ctx context.Context, remove bool) (lists.LauncherCleanup, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if remove {
		c.removes++
	} else {
		c.checks++
	}
	if c.err != nil {
		return lists.LauncherCleanup{}, c.err
	}
	out := lists.LauncherCleanup{Schema: lists.Schema, Found: c.found, Servers: c.servers, DryRun: !remove}
	if remove {
		c.servers = 0
	}
	return out, nil
}

func (c *fakeCleaner) set(servers int, err error) {
	c.mu.Lock()
	c.servers, c.err = servers, err
	c.mu.Unlock()
}

// The Join screen offers to remove potato's servers from the SPT launcher
// while there are some, never during a join, and recounts after one.
func TestLauncherCleanup(t *testing.T) {
	logs := &serviceLog{}
	r := &fakeRunner{}
	c := &fakeCleaner{found: true, servers: 2}
	s := NewPotatoService(Dependencies{Runner: r, Launcher: c, EmitLog: logs.add})
	if err := s.CheckLauncher(); err != nil {
		t.Fatal(err)
	}
	if got := s.State().LauncherServers; got != 2 {
		t.Fatalf("counted %d servers, want 2", got)
	}

	if err := s.StartJoin(appLink(t, "fika", []uint16{6969}, nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveLauncherServers(); err == nil || !strings.Contains(err.Error(), "stop joining") {
		t.Fatalf("removed during a join: %v", err)
	}
	// A join ending counts again: it may have added one.
	c.set(3, nil)
	s.StopJoin(s.State().Join.Run)
	r.joinProc.waitCh <- errors.New("killed")
	waitFor(t, "a recount", func() bool { return s.State().LauncherServers == 3 })

	if err := s.RemoveLauncherServers(); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.LauncherServers != 0 || st.LauncherBusy || st.LauncherMessage != "Removed 3 potato servers from your SPT launcher." || st.LauncherError != "" {
		t.Fatalf("after removing: %+v", st)
	}
	if !logs.has("join", st.LauncherMessage) {
		t.Fatal("the removal isn't logged")
	}
}

// Why a removal failed goes to the Join screen, not the log, which only
// hears where to look; an open launcher gets its own advice, and a
// failed count just hides the offer.
func TestLauncherCleanupFails(t *testing.T) {
	logs := &serviceLog{}
	c := &fakeCleaner{found: true, servers: 1}
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, Launcher: c, EmitLog: logs.add})
	s.CheckLauncher()

	home := "C:\\" + "Users" + "\\someone\\SPT"
	c.set(1, &cliError{What: "remove potato's servers from the SPT launcher", Message: "reading " + home + ": broken"})
	err := s.RemoveLauncherServers()
	if err == nil || strings.Contains(err.Error(), "someone") {
		t.Fatalf("error: %v", err)
	}
	if got := s.State(); strings.Contains(got.LauncherError, "someone") || !strings.Contains(got.LauncherError, "[user]") || got.LauncherBusy || got.LauncherServers != 1 {
		t.Fatalf("state: %+v", got)
	}
	c.set(1, &cliError{What: "remove", Code: codeLauncherOpen, Message: "close the SPT launcher first"})
	if err := s.RemoveLauncherServers(); err == nil {
		t.Fatal("no error with the launcher open")
	}
	if got := s.State().LauncherError; !strings.HasPrefix(got, "Close the SPT launcher first") {
		t.Fatalf("launcher open: %q", got)
	}
	for _, e := range logs.all() {
		if strings.Contains(e.Message, "someone") {
			t.Fatalf("the log names a folder: %q", e.Message)
		}
	}

	c.set(0, errors.New("potato is too old"))
	s.CheckLauncher()
	if got := s.State().LauncherServers; got != 0 {
		t.Fatalf("a failed count shows %d", got)
	}

	// Without SPT beside potato.exe there's nothing to remove.
	c.set(0, nil)
	c.mu.Lock()
	c.found = false
	c.mu.Unlock()
	if err := s.RemoveLauncherServers(); err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.LauncherError != "" || !strings.Contains(got.LauncherMessage, "no longer finds SPT") {
		t.Fatalf("not found: %+v", got)
	}
}

// A join waits for a removal, and a new count, or a new join, clears the
// last removal's report.
func TestLauncherCleanupReport(t *testing.T) {
	r := &fakeRunner{}
	c := &fakeCleaner{found: true, servers: 2}
	s := NewPotatoService(Dependencies{Runner: r, Launcher: c})
	s.CheckLauncher()
	if err := s.RemoveLauncherServers(); err != nil {
		t.Fatal(err)
	}
	s.CheckLauncher() // still none: the report stays
	if got := s.State().LauncherMessage; got == "" {
		t.Fatal("an unchanged count cleared the report")
	}
	c.set(1, nil)
	s.CheckLauncher()
	if got := s.State(); got.LauncherMessage != "" || got.LauncherServers != 1 {
		t.Fatalf("after a new count: %+v", got)
	}

	s.update(func(st *UIState) { st.LauncherBusy = true })
	if err := s.StartJoin(appLink(t, "fika", []uint16{6969}, nil)); err == nil {
		t.Fatal("a join started during a removal")
	}
	s.update(func(st *UIState) { st.LauncherBusy, st.LauncherError = false, "Close the SPT launcher first." })
	if err := s.StartJoin(appLink(t, "fika", []uint16{6969}, nil)); err != nil {
		t.Fatal(err)
	}
	if got := s.State().LauncherError; got != "" {
		t.Fatalf("a new join kept the error %q", got)
	}
}
