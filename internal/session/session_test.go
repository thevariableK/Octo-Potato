package session

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/forward"
)

// fakeHost is shared by fake clients: whether it answers, and how.
type fakeHost struct {
	up       atomic.Bool
	endpoint atomic.Value // string; "" means relayed
}

type fakeClient struct {
	h      *fakeHost
	closed atomic.Bool
}

// Ping succeeds as soon as the host is up, like tailcat's, which resends
// its handshake every second until the timeout.
func (c *fakeClient) Ping(ctx context.Context) (tailcat.PingResult, error) {
	for !c.h.up.Load() {
		select {
		case <-ctx.Done():
			return tailcat.PingResult{}, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	return tailcat.PingResult{Latency: time.Millisecond}, nil
}

func (c *fakeClient) DiscoPing(ctx context.Context) (*ipnstate.PingResult, error) {
	if c.closed.Load() || !c.h.up.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ep, _ := c.h.endpoint.Load().(string)
	return &ipnstate.PingResult{Endpoint: ep, DERPRegionCode: "test", LatencySeconds: 0.01}, nil
}

func (c *fakeClient) DialTCPPort(context.Context, uint16) (net.Conn, error) {
	return nil, errors.ErrUnsupported
}

func (c *fakeClient) DialUDPPort(context.Context, uint16) (tailcat.ConnPacketConn, error) {
	return nil, errors.ErrUnsupported
}

func (c *fakeClient) Close() error { c.closed.Store(true); return nil }

type recorder struct {
	mu     sync.Mutex
	states []State
}

func (r *recorder) add(s Status) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.states) == 0 || r.states[len(r.states)-1] != s.State {
		r.states = append(r.states, s.State)
	}
}

func (r *recorder) waitFor(t *testing.T, want State) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		n := len(r.states)
		last := Connecting
		if n > 0 {
			last = r.states[n-1]
		}
		r.mu.Unlock()
		if last == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t.Fatalf("never reached %v; states: %v", want, r.states)
}

func TestLifecycle(t *testing.T) {
	h := &fakeHost{}
	h.up.Store(true)
	h.endpoint.Store("")
	first := &fakeClient{h: h}
	var made atomic.Int32
	s := New(first, func() Client { made.Add(1); return &fakeClient{h: h} })
	s.Interval, s.PingTimeout, s.LostAfter = 10*time.Millisecond, 20*time.Millisecond, 2
	rec := &recorder{}
	s.OnChange = rec.add

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go s.Run(ctx)

	rec.waitFor(t, Relayed)
	h.endpoint.Store("1.2.3.4:5")
	rec.waitFor(t, Direct)
	if p := s.Status().Path; p != "1.2.3.4:5" {
		t.Errorf("path = %q", p)
	}

	h.up.Store(false) // host goes away
	rec.waitFor(t, Lost)
	time.Sleep(50 * time.Millisecond)
	if s.Status().State != Lost {
		t.Fatal("recovered while the host was still down")
	}

	h.up.Store(true) // host is back
	rec.waitFor(t, Direct)
	if !first.closed.Load() {
		t.Error("old client not closed after reconnect, its stalled conns would linger")
	}
	if s.current() == Client(first) {
		t.Error("client not replaced")
	}
	if s.Status().Reconnects != 1 {
		t.Errorf("Reconnects = %d, want 1", s.Status().Reconnects)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	h := &fakeHost{}
	s := New(&fakeClient{h: h}, func() Client { return &fakeClient{h: h} })
	s.Interval, s.PingTimeout, s.LostAfter = time.Millisecond, 5*time.Millisecond, 1
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond) // now stuck reconnecting to a dead host
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't return after cancel")
	}
}

// TestHostRestart runs a real tailcat host, restarts it with the same
// identity, and checks the session notices, reconnects, and carries new
// connections again.
func TestHostRestart(t *testing.T) {
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	reg := dm.Regions[1]
	hostKey, psk := key.NewNode(), tailcat.NewPresharedKey()
	const port = 80

	startHost := func(msg string) *tailcat.Server {
		srv := &tailcat.Server{
			Key: hostKey, PresharedKey: psk, Region: reg,
			Logf: func(string, ...any) {},
			OnTCP: func(p uint16) func(net.Conn) {
				if p != port {
					return nil
				}
				return func(c net.Conn) { io.WriteString(c, msg); c.Close() }
			},
			OnUDP: func(p uint16) func(tailcat.ConnPacketConn) {
				if p != port {
					return nil
				}
				return func(c tailcat.ConnPacketConn) {
					defer c.Close()
					buf := make([]byte, 64)
					for {
						if _, err := c.Read(buf); err != nil {
							return
						}
						c.Write([]byte(msg))
					}
				}
			},
		}
		if err := srv.Start(); err != nil {
			t.Fatal(err)
		}
		return srv
	}
	srv := startHost("v1")
	addr := srv.TailcatAddr()

	ck := key.NewNode()
	newClient := func() Client {
		return &tailcat.Client{Server: addr, Key: ck, Logf: func(string, ...any) {}}
	}
	c := newClient()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	s := New(c, newClient)
	s.Interval, s.PingTimeout, s.LostAfter = 200*time.Millisecond, time.Second, 2
	rec := &recorder{}
	s.OnChange = rec.add
	t.Cleanup(func() { s.Close() })
	go s.Run(ctx)

	read := func() (string, error) {
		dctx, dcancel := context.WithTimeout(ctx, 3*time.Second)
		defer dcancel()
		conn, err := s.DialTCPPort(dctx, port)
		if err != nil {
			return "", err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		b, err := io.ReadAll(conn)
		return string(b), err
	}
	if got, err := read(); got != "v1" {
		t.Fatalf("before restart: %q, %v", got, err)
	}

	// A game socket talking UDP through the forwarder, as in a raid.
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	u := &forward.UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) { return s.DialUDPPort(ctx, port) },
		Logf: t.Logf,
	}
	go u.Serve(ctx)
	game, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { game.Close() })
	udpRead := func(want string, within time.Duration) {
		t.Helper()
		buf := make([]byte, 64)
		deadline := time.Now().Add(within)
		for time.Now().Before(deadline) {
			game.WriteTo([]byte("ping"), local.LocalAddr())
			game.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			n, _, err := game.ReadFrom(buf)
			if err == nil && string(buf[:n]) == want {
				return
			}
		}
		t.Fatalf("no UDP reply %q from the same game socket", want)
	}
	udpRead("v1", 10*time.Second)

	srv.Close()
	rec.waitFor(t, Lost)

	srv = startHost("v2")
	t.Cleanup(func() { srv.Close() })
	deadline := time.Now().Add(30 * time.Second)
	for {
		st := s.Status().State
		if st == Direct || st == Relayed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no reconnect after host restart; state %v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got, err := read(); got != "v2" {
		t.Fatalf("after restart: %q, %v", got, err)
	}
	// The same game socket recovers without the game doing anything.
	udpRead("v2", 15*time.Second)
}

func TestStatusString(t *testing.T) {
	for st, want := range map[Status]string{
		{State: Direct, Path: "1.2.3.4:5", Latency: 300 * time.Microsecond}: "direct to 1.2.3.4:5, <1ms",
		{State: Relayed, Path: "relay sea", Latency: 81 * time.Millisecond}: "relayed via relay sea, 81ms",
		{State: Lost}: "lost: the host is offline",
	} {
		if got := st.String(); !strings.HasPrefix(got, want) {
			t.Errorf("%v: got %q, want prefix %q", st.State, got, want)
		}
	}
}
