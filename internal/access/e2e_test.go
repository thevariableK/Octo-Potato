package access

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"
)

// TestTunnelApproveAndKick checks the store against a real tailcat server:
// an unapproved friend can't get in, an approved one can, and a kicked one
// is cut off and stays out.
func TestTunnelApproveAndKick(t *testing.T) {
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	reg := dm.Regions[1]

	store, _ := Load("", false, nil)
	pending := make(chan Entry, 1)
	store.OnPending = func(e Entry) { pending <- e }

	const port = 80
	s := &tailcat.Server{
		Region:      reg,
		AllowClient: store.Allow,
		Logf:        func(string, ...any) {},
		OnTCP: func(p uint16) func(net.Conn) {
			if p != port {
				return nil
			}
			return func(c net.Conn) { io.WriteString(c, "hi"); c.Close() }
		},
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	ck := key.NewNode()
	c := &tailcat.Client{Server: s.TailcatAddr(), Key: ck, Logf: func(string, ...any) {}}
	t.Cleanup(func() { c.Close() })

	ctx := t.Context()
	short := func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, 3*time.Second) }

	// Not yet approved: ignored.
	pctx, cancel := short()
	_, err := c.Ping(pctx)
	cancel()
	if err == nil {
		t.Fatal("unapproved client got in")
	}
	select {
	case e := <-pending:
		if e.Key != ck.Public() {
			t.Fatalf("pending key %v, want %v", e.Key, ck.Public())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("host never heard about the pending client")
	}

	// Approved: admitted on the client's next retry.
	if _, err := store.Approve(ID(ck.Public()), "friend"); err != nil {
		t.Fatal(err)
	}
	pctx, cancel = context.WithTimeout(ctx, 20*time.Second)
	_, err = c.Ping(pctx)
	cancel()
	if err != nil {
		t.Fatalf("approved client still refused: %v", err)
	}
	readHi := func() error {
		dctx, cancel := short()
		defer cancel()
		conn, err := c.DialTCPPort(dctx, port)
		if err != nil {
			return err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		b := make([]byte, 2)
		_, err = io.ReadFull(conn, b)
		return err
	}
	if err := readHi(); err != nil {
		t.Fatalf("approved client can't use the tunnel: %v", err)
	}

	// Kicked: block first, then disconnect, as the console does.
	if _, err := store.Block("friend"); err != nil {
		t.Fatal(err)
	}
	if !s.DisconnectClient(ck.Public()) {
		t.Fatal("DisconnectClient: client wasn't connected")
	}
	if err := readHi(); err == nil {
		t.Fatal("kicked client can still use the tunnel")
	}
	// And it can't come back with a fresh client using the same key.
	c2 := &tailcat.Client{Server: s.TailcatAddr(), Key: ck, Logf: func(string, ...any) {}}
	t.Cleanup(func() { c2.Close() })
	pctx, cancel = short()
	_, err = c2.Ping(pctx)
	cancel()
	if err == nil {
		t.Fatal("kicked client reconnected")
	}
}
