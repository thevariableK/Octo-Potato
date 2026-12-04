package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// What potato did with the SPT launcher replaces the Join screen's
// directions, and follows a launcher that closes later.
func TestJoinLauncherHelp(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(appLink(t, "fika", []uint16{6969}, []uint16{25565})); err != nil {
		t.Fatal(err)
	}
	launcherEvent := func(state, reason string) *stream.Launcher {
		return &stream.Launcher{Type: stream.TypeLauncher, State: state, Reason: reason, Name: "potato: friend abc", Address: "127.0.0.1:6969"}
	}
	// Before forwarding, nothing to direct.
	r.joinEvent(launcherEvent(stream.LauncherAdded, ""))
	if got := s.State().Join; got.AccessHelp != "" {
		t.Fatalf("directions before forwarding: %+v", got)
	}
	r.joinEvent(forwarding)
	waitFor(t, "forwarding", func() bool { return s.State().Join.Phase == PhaseReady })
	if got := s.State().Join.AccessHelp; !strings.Contains(got, "If the log") {
		t.Fatalf("plan's directions: %q", got)
	}
	for _, c := range []struct{ state, reason, says string }{
		{stream.LauncherWaiting, "", "launcher is open"},
		{stream.LauncherAdded, "", `added this server to your SPT launcher as "potato: friend abc"`},
		{stream.LauncherUpdated, "", `pointed "potato: friend abc"`},
		{stream.LauncherPresent, "", "already"},
		{stream.LauncherManual, stream.LauncherNotFound, "didn't find SPT"},
		{stream.LauncherManual, stream.LauncherError, "signal log says why"},
		{stream.LauncherManual, stream.LauncherOff, "yourself"},
		{"something-new", "", "yourself"},
	} {
		r.joinEvent(launcherEvent(c.state, c.reason))
		if got := s.State().Join; got.Phase != PhaseReady || !strings.Contains(got.AccessHelp, c.says) {
			t.Errorf("%s/%s: %q", c.state, c.reason, got.AccessHelp)
		}
	}
	s.StopJoin(s.State().Join.Run)
	r.joinProc.waitCh <- errors.New("killed")
	waitFor(t, "idle", func() bool { return s.State().Join.Phase == PhaseIdle })
}
