package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/access"
)

type fakeServer struct {
	connected    map[key.NodePublic]bool
	disconnected []key.NodePublic
}

func (f *fakeServer) DisconnectClient(k key.NodePublic) bool {
	f.disconnected = append(f.disconnected, k)
	was := f.connected[k]
	delete(f.connected, k)
	return was
}

func TestConsole(t *testing.T) {
	store, err := access.Load(filepath.Join(t.TempDir(), "friends.json"), false, writeFileAtomic)
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := key.NewNode().Public(), key.NewNode().Public()
	store.Allow(alice)
	store.Allow(bob)
	srv := &fakeServer{connected: map[key.NodePublic]bool{}}

	run := func(cmd string) string { return handleCommand(cmd, store, srv) }
	expect := func(cmd, want string) {
		t.Helper()
		if got := run(cmd); !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want it to contain %q", cmd, got, want)
		}
	}

	expect("list", "pending")
	expect("allow "+access.ID(alice)+" Alice Smith", "allowed Alice Smith")
	if !store.Allow(alice) {
		t.Fatal("allow didn't take effect")
	}
	srv.connected[alice] = true
	expect("kick alice smith", "kicked and blocked")
	if store.Allow(alice) {
		t.Fatal("kick didn't block")
	}
	if len(srv.disconnected) != 1 || srv.disconnected[0] != alice {
		t.Fatalf("disconnected %v, want alice", srv.disconnected)
	}
	expect("kick "+access.ID(bob), "weren't connected")
	expect("allow "+access.ID(alice), "allowed Alice Smith") // undo keeps the name
	expect("deny nobody", "error: no friend")
	expect("allow", "error: which friend")
	expect("dance", "unknown command")
	expect("help", "kick <id>")
	if got := run("   "); got != "" {
		t.Errorf("blank line produced %q", got)
	}
}

type scriptedPinger struct {
	fails int
	calls int
}

func (p *scriptedPinger) Ping(ctx context.Context) (tailcat.PingResult, error) {
	p.calls++
	if p.calls <= p.fails {
		return tailcat.PingResult{}, errors.New("relay unreachable")
	}
	return tailcat.PingResult{Latency: time.Millisecond}, nil
}

func TestWaitForHostRetries(t *testing.T) {
	old := pingRetryFloor
	pingRetryFloor = 10 * time.Millisecond
	defer func() { pingRetryFloor = old }()

	p := &scriptedPinger{fails: 3}
	if _, err := waitForHost(t.Context(), p, "abc"); err != nil {
		t.Fatal(err)
	}
	if p.calls != 4 {
		t.Fatalf("pinged %d times, want 4", p.calls)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := waitForHost(ctx, &scriptedPinger{fails: 1 << 30}, "abc"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait returned %v", err)
	}
}

func TestClientKeyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	k1, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if k1.Public() != k2.Public() {
		t.Fatal("client ID changed between runs; host approvals would be lost")
	}
}
