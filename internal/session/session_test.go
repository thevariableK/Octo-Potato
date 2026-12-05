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

	"github.com/thevariableK/Octo-Potato/internal/forward"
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
	var reusedKeyWhileOldOpen atomic.Bool
	s := New(first, func() Client {
		made.Add(1)
		if !first.closed.Load() {
			reusedKeyWhileOldOpen.Store(true)
		}
		return &fakeClient{h: h}
	})
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = 10*time.Millisecond, 20*time.Millisecond, 2, 5*time.Millisecond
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
	if c, _ := s.current(ctx); c == Client(first) {
		t.Error("client not replaced")
	}
	if reusedKeyWhileOldOpen.Load() {
		t.Error("a new client was started while the old one (same key) was still open")
	}
	if s.Status().Reconnects != 1 {
		t.Errorf("Reconnects = %d, want 1", s.Status().Reconnects)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	h := &fakeHost{}
	s := New(&fakeClient{h: h}, func() Client { return &fakeClient{h: h} })
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = time.Millisecond, 5*time.Millisecond, 1, time.Millisecond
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
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = 200*time.Millisecond, time.Second, 2, 100*time.Millisecond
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
		Logf: func(string, ...any) {}, // may log after the test returns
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

	// Keep the game talking through the whole outage, as in a raid: the
	// stalled old client must not keep the new one from reconnecting.
	stopGame := make(chan struct{})
	var gameDone sync.WaitGroup
	gameDone.Add(1)
	go func() {
		defer gameDone.Done()
		for {
			select {
			case <-stopGame:
				return
			case <-time.After(20 * time.Millisecond):
				game.WriteTo([]byte("ping"), local.LocalAddr())
			}
		}
	}()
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
	close(stopGame)
	gameDone.Wait()
	// The same game socket recovers without the game doing anything.
	udpRead("v2", 15*time.Second)
}

func TestDialWaitsWhileLost(t *testing.T) {
	h := &fakeHost{}
	h.up.Store(true)
	h.endpoint.Store("")
	s := New(&fakeClient{h: h}, func() Client { return &fakeClient{h: h} })
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = 5*time.Millisecond, 10*time.Millisecond, 1, 5*time.Millisecond
	rec := &recorder{}
	s.OnChange = rec.add
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go s.Run(ctx)

	h.up.Store(false)
	rec.waitFor(t, Lost)
	dctx, dcancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer dcancel()
	t0 := time.Now()
	_, err := s.DialUDPPort(dctx, 1)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(t0) < 90*time.Millisecond {
		t.Fatalf("dial while lost returned %v after %v; want it to wait for the host", err, time.Since(t0))
	}

	// A dial waiting when the host comes back goes through the new client.
	got := make(chan error, 1)
	go func() {
		_, err := s.DialUDPPort(ctx, 1)
		got <- err
	}()
	time.Sleep(20 * time.Millisecond)
	h.up.Store(true)
	select {
	case err := <-got:
		if !errors.Is(err, errors.ErrUnsupported) { // the fake's dial result
			t.Fatalf("waiting dial: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting dial never resumed after reconnect")
	}
}

func TestCloseDuringReconnect(t *testing.T) {
	h := &fakeHost{}
	var mu sync.Mutex
	var made []*fakeClient
	s := New(&fakeClient{h: h}, func() Client {
		mu.Lock()
		defer mu.Unlock()
		c := &fakeClient{h: h}
		made = append(made, c)
		return c
	})
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = time.Millisecond, 5*time.Millisecond, 1, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond) // reconnecting to a dead host
	h.up.Store(true)                  // a reconnect may succeed right as we close
	s.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept going after Close")
	}
	if _, err := s.DialTCPPort(ctx, 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("dial after Close: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, c := range made {
		if !c.closed.Load() {
			t.Errorf("client %d leaked: still open after Close", i)
		}
	}
}

func TestStateStringOutOfRange(t *testing.T) {
	if got := State(9).String(); got != "State(9)" {
		t.Fatalf("got %q", got)
	}
}

func TestStatusString(t *testing.T) {
	for st, want := range map[Status]string{
		{State: Direct, Path: "1.2.3.4:5", Latency: 300 * time.Microsecond}: "direct to 1.2.3.4:5, <1ms",
		{State: Relayed, Path: "sea", Latency: 81 * time.Millisecond}:       "relayed via sea, 81ms",
		{State: Lost}: "lost: the host is offline",
	} {
		if got := st.String(); !strings.HasPrefix(got, want) {
			t.Errorf("%v: got %q, want prefix %q", st.State, got, want)
		}
	}
}

// A relay's region code comes from the invite: it reaches the terminal
// without control characters, and short.
func TestClassifyRegionCode(t *testing.T) {
	esc := string(rune(0x1b))
	_, where := classify(&ipnstate.PingResult{DERPRegionCode: esc + "[2Jfra" + esc + "]0;owned" + string(rune(7)) + strings.Repeat("x", 64)})
	if strings.ContainsFunc(where, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		t.Fatalf("control characters passed: %q", where)
	}
	if n := len([]rune(where)); n > 32 {
		t.Fatalf("region code %d characters long", n)
	}
	if _, where := classify(&ipnstate.PingResult{DERPRegionCode: "fra"}); where != "fra" {
		t.Fatalf("plain region code = %q", where)
	}
	if _, where := classify(&ipnstate.PingResult{DERPRegionCode: "1"}); where != "relay 1" {
		t.Fatalf("numbered region = %q, want relay 1", where)
	}
	if _, where := classify(&ipnstate.PingResult{DERPRegionCode: esc}); where != "relay" {
		t.Fatalf("all-control region code = %q, want relay", where)
	}
}

type failingPingClient struct{ fakeClient }

func (c *failingPingClient) Ping(context.Context) (tailcat.PingResult, error) {
	return tailcat.PingResult{}, errors.New("no network")
}

type blockingPingClient struct {
	fakeClient
	pingStarted chan struct{}
}

func (c *blockingPingClient) Ping(ctx context.Context) (tailcat.PingResult, error) {
	select {
	case c.pingStarted <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return tailcat.PingResult{}, ctx.Err()
}

// Close must interrupt an in-flight reconnect Ping and a long retry backoff
// without waiting for their timeouts or creating a new client afterward.
func TestCloseInterruptsReconnectAndBackoff(t *testing.T) {
	// 1. Close while Ping is blocked against an offline host.
	h := &fakeHost{}
	started := make(chan struct{}, 1)
	var count atomic.Int32
	s := New(&fakeClient{h: h}, func() Client {
		count.Add(1)
		return &blockingPingClient{fakeClient: fakeClient{h: h}, pingStarted: started}
	})
	s.Interval, s.PingTimeout, s.LostAfter, s.RetryDelay = time.Millisecond, 5*time.Millisecond, 1, 10*time.Second
	done := make(chan struct{})
	go func() { s.Run(t.Context()); close(done) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("reconnect Ping never started")
	}
	s.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not interrupt blocked reconnect Ping")
	}

	// 2. Close during a long retry backoff sleep: Run exits promptly and
	// never constructs another client.
	h2 := &fakeHost{}
	var tries atomic.Int32
	tried := make(chan struct{}, 1)
	s2 := New(&fakeClient{h: h2}, func() Client {
		tries.Add(1)
		select {
		case tried <- struct{}{}:
		default:
		}
		// A Ping that fails at once (no network) sends reconnect into
		// its RetryDelay backoff, not a Ping's 10s timeout.
		return &failingPingClient{fakeClient: fakeClient{h: h2}}
	})
	s2.Interval, s2.PingTimeout, s2.LostAfter, s2.RetryDelay = time.Millisecond, 5*time.Millisecond, 1, 10*time.Second
	done2 := make(chan struct{})
	go func() { s2.Run(t.Context()); close(done2) }()
	select {
	case <-tried:
	case <-time.After(2 * time.Second):
		t.Fatal("first reconnect attempt never happened")
	}
	time.Sleep(20 * time.Millisecond) // now sleeping in the 10s backoff
	s2.Close()
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("Close did not interrupt reconnect backoff sleep")
	}
	if n := tries.Load(); n != 1 {
		t.Fatalf("NewClient called %d times, want 1 (should not create a client after Close)", n)
	}
}
