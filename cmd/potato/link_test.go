package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/access"
	"github.com/thevariableK/literate-octo-potato/internal/invite"
)

func testInvite(t *testing.T) (string, key.NodePublic) {
	t.Helper()
	k := key.NewNode().Public()
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: k},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	return invite.Format(ci.Addr(), []uint16{6969}, []uint16{25565}, 0), k
}

// stubJoin replaces runJoin and records its arguments. Like a real join,
// it returns cleanly only when the user presses Ctrl+C, which it simulates
// by calling cancel (if non-nil) before returning.
func stubJoin(t *testing.T, cancel context.CancelFunc) *[][]string {
	t.Helper()
	var calls [][]string
	old := joinFunc
	joinFunc = func(_ context.Context, args []string) error {
		calls = append(calls, args)
		if cancel != nil {
			cancel()
		}
		return nil
	}
	t.Cleanup(func() { joinFunc = old })
	return &calls
}

func TestLinkConfirm(t *testing.T) {
	link, hk := testInvite(t)
	for _, answer := range []string{"y\n", "YES\n", " y \n"} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := stubJoin(t, cancel)
		var out strings.Builder
		if err := runLink(ctx, []string{link}, strings.NewReader(answer), &out); err != nil {
			t.Fatalf("answer %q: %v", answer, err)
		}
		if !strings.Contains(out.String(), access.ID(hk)) {
			t.Errorf("prompt doesn't show the host ID:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "[y/N]") {
			t.Errorf("prompt doesn't default to no:\n%s", out.String())
		}
		// The link must reach join after "--", so it can't act as a flag.
		if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"--", link}) {
			t.Errorf("answer %q: join called with %v", answer, *calls)
		}
	}
}

func TestLinkDecline(t *testing.T) {
	link, _ := testInvite(t)
	calls := stubJoin(t, nil)
	// Only an explicit y/yes joins; Enter alone does not.
	for _, answer := range []string{"n\n", "\n", "sure\n"} {
		var out strings.Builder
		if err := runLink(t.Context(), []string{link}, strings.NewReader(answer), &out); err != nil {
			t.Fatalf("answer %q: %v", answer, err)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("joined without an explicit yes: %v", *calls)
	}
	// A closed console is not consent.
	var out strings.Builder
	if err := runLink(t.Context(), []string{link}, strings.NewReader(""), &out); err == nil || len(*calls) != 0 {
		t.Fatalf("closed console: err %v, joins %d", err, len(*calls))
	}
}

func TestLinkRejectsBadInput(t *testing.T) {
	link, _ := testInvite(t)
	calls := stubJoin(t, nil)
	for _, args := range [][]string{
		nil,
		{"-tcp", "1"},
		{link, "-expose"},
		{"https://example.com/" + link},
		{"potato://join/garbage"},
	} {
		var out strings.Builder
		err := runLink(t.Context(), args, strings.NewReader("y\n\n"), &out)
		if !errors.Is(err, errShown) {
			t.Errorf("%q: err = %v, want the error shown", args, err)
		}
		if !strings.Contains(out.String(), "Press Enter to close") {
			t.Errorf("%q: window would close before the error can be read", args)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("joined with bad input: %v", *calls)
	}
}

func TestLinkJoinErrorIsShown(t *testing.T) {
	link, _ := testInvite(t)
	old := joinFunc
	joinFunc = func(context.Context, []string) error { return errors.New("port 6969 in use") }
	t.Cleanup(func() { joinFunc = old })
	var out strings.Builder
	err := runLink(t.Context(), []string{link}, strings.NewReader("y\n\n"), &out)
	if !errors.Is(err, errShown) || !strings.Contains(out.String(), "port 6969 in use") {
		t.Fatalf("err %v, output:\n%s", err, out.String())
	}
}

func TestLinkUnexpectedStopIsShown(t *testing.T) {
	link, _ := testInvite(t)
	stubJoin(t, nil) // returns nil without Ctrl+C
	var out strings.Builder
	err := runLink(t.Context(), []string{link}, strings.NewReader("y\n\n"), &out)
	if !errors.Is(err, errShown) || !strings.Contains(out.String(), "stopped unexpectedly") {
		t.Fatalf("err %v, output:\n%s", err, out.String())
	}
}

func TestLinkShowsEffectivePorts(t *testing.T) {
	link, _ := testInvite(t)
	addr := strings.SplitN(strings.TrimPrefix(link, "potato://join/"), "?", 2)[0]
	stubJoin(t, nil)
	var out strings.Builder
	runLink(t.Context(), []string{"potato:" + addr}, strings.NewReader("n\n"), &out)
	if !strings.Contains(out.String(), "TCP 6969, UDP 25565") {
		t.Fatalf("portless link didn't show the default ports join will open:\n%s", out.String())
	}
}

func TestLinkCtrlCAtPrompt(t *testing.T) {
	link, _ := testInvite(t)
	calls := stubJoin(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	pr, pw := io.Pipe() // a console nobody types into
	defer pw.Close()
	done := make(chan error, 1)
	go func() { done <- runLink(ctx, []string{link}, pr, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil || len(*calls) != 0 {
			t.Fatalf("Ctrl+C at the prompt: err %v, joins %d", err, len(*calls))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ctrl+C didn't interrupt the prompt")
	}
}
