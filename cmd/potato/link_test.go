package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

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
	return invite.Format(ci.Addr(), []uint16{6969}, []uint16{25565}), k
}

// stubJoin records what runLink would join with.
func stubJoin(t *testing.T) *[][]string {
	t.Helper()
	var calls [][]string
	old := joinFunc
	joinFunc = func(_ context.Context, args []string) error {
		calls = append(calls, args)
		return nil
	}
	t.Cleanup(func() { joinFunc = old })
	return &calls
}

func TestLinkConfirm(t *testing.T) {
	link, hk := testInvite(t)
	for _, answer := range []string{"\n", "y\n", "YES\n"} {
		calls := stubJoin(t)
		var out strings.Builder
		if err := runLink(t.Context(), []string{link}, strings.NewReader(answer), &out); err != nil {
			t.Fatalf("answer %q: %v", answer, err)
		}
		if !strings.Contains(out.String(), access.ID(hk)) {
			t.Errorf("prompt doesn't show the host ID:\n%s", out.String())
		}
		// The link must reach join after "--", so it can't act as a flag.
		if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"--", link}) {
			t.Errorf("answer %q: join called with %v", answer, *calls)
		}
	}
}

func TestLinkDecline(t *testing.T) {
	link, _ := testInvite(t)
	calls := stubJoin(t)
	var out strings.Builder
	if err := runLink(t.Context(), []string{link}, strings.NewReader("n\n"), &out); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatal("joined after the user said no")
	}
	// A closed console is not consent.
	if err := runLink(t.Context(), []string{link}, strings.NewReader(""), &out); err == nil || len(*calls) != 0 {
		t.Fatalf("closed console: err %v, joins %d", err, len(*calls))
	}
}

func TestLinkRejectsBadInput(t *testing.T) {
	link, _ := testInvite(t)
	calls := stubJoin(t)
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
