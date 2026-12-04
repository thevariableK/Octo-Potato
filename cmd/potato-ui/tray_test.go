package main

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTrayStatus(t *testing.T) {
	idle := TunnelState{Phase: PhaseIdle}
	for _, c := range []struct {
		host, join TunnelState
		pending    []string
		runs       bool
		tip        string
	}{
		{idle, idle, nil, false, "Potato"},
		{TunnelState{Phase: PhaseStarting}, idle, nil, true, "Potato: starting to host"},
		{TunnelState{Phase: PhaseReady, Invite: "potato://join/secret"}, idle, nil, true, "Potato: hosting"},
		{TunnelState{Phase: PhaseReady}, idle, []string{"aaaa111111"}, true, "Potato: hosting, a friend waiting to join"},
		{TunnelState{Phase: PhaseReady}, TunnelState{Phase: PhaseReady}, []string{"a", "b"}, true, "Potato: hosting, 2 friends waiting to join; joined"},
		{TunnelState{Phase: PhaseError, Message: "failed"}, TunnelState{Phase: PhaseStarting}, nil, true, "Potato: hosting stopped; joining"},
		{idle, TunnelState{Phase: PhaseStopping}, nil, true, "Potato: leaving"},
		{TunnelState{Phase: PhaseStopping}, TunnelState{Phase: PhaseError}, nil, true, "Potato: stopping the share; joining stopped"},
		{TunnelState{Phase: PhaseError}, TunnelState{Phase: PhaseError}, nil, false, "Potato: hosting stopped; joining stopped"},
	} {
		st := UIState{Host: c.host, Join: c.join, PendingFriends: c.pending}
		if got := runsInBackground(st); got != c.runs {
			t.Errorf("runsInBackground(host %s, join %s) = %v", c.host.Phase, c.join.Phase, got)
		}
		tip := trayTooltip(st)
		if tip != c.tip {
			t.Errorf("trayTooltip(host %s, join %s) = %q, want %q", c.host.Phase, c.join.Phase, tip, c.tip)
		}
		if strings.Contains(tip, "potato://") || utf8.RuneCountInString(tip) > maxTrayTip {
			t.Errorf("tooltip %q", tip)
		}
	}
}

func TestTrayIcon(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(trayIcon()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("bounds %v", b)
	}
	// The corners are clear and the middle isn't.
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatal("a corner is drawn")
	}
	if _, _, _, a := img.At(16, 16).RGBA(); a == 0 {
		t.Fatal("the middle is clear")
	}
}
