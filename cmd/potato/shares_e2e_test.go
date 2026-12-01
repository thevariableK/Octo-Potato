package main

import (
	"context"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/access"
)

// TestSharesKeepSeparateGuestLists runs two shares at once against the same
// relay, as two host identities. A friend approved on one share gets in
// there and is held pending on the other.
func TestSharesKeepSeparateGuestLists(t *testing.T) {
	useConfigDir(t)
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	reg := dm.Regions[1]

	friend := key.NewNode()
	serve := func(name string) (*tailcat.Server, *hostSetup) {
		hs := start(t, shareOpts(name, nil))
		t.Cleanup(hs.Release)
		s := &tailcat.Server{
			Key: hs.keys.Node, PresharedKey: hs.keys.PSK, Region: reg,
			AllowClient: hs.store.Allow, Logf: func(string, ...any) {},
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s, hs
	}
	sa, a := serve("alpha")
	sb, b := serve("beta")
	if sa.TailcatAddr() == sb.TailcatAddr() {
		t.Fatal("two shares have the same invite address")
	}

	ping := func(s *tailcat.Server, d time.Duration) error {
		c := &tailcat.Client{Server: s.TailcatAddr(), Key: friend, Logf: func(string, ...any) {}}
		defer c.Close()
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		_, err := c.Ping(ctx)
		return err
	}

	// The friend asks to join alpha, and alpha's host approves them.
	ping(sa, 2*time.Second)
	if _, err := a.store.Approve(access.ID(friend.Public()), ""); err != nil {
		t.Fatal(err)
	}
	if err := ping(sa, 20*time.Second); err != nil {
		t.Fatalf("approved friend can't reach alpha: %v", err)
	}
	if err := ping(sb, 3*time.Second); err == nil {
		t.Fatal("alpha's approval let the friend into beta")
	}
	if e, err := b.store.Lookup(access.ID(friend.Public())); err != nil || e.Status != access.Pending {
		t.Errorf("beta should hold the friend as pending: %+v, %v", e, err)
	}
}
