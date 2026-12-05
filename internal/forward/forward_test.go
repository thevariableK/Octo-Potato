package forward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"
)

var loopback = netip.MustParseAddr("127.0.0.1")

// udpEcho replies to each datagram with "<sender port>:<payload>", so tests
// can tell which source address the far end saw.
func udpEcho(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, src, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			c.WriteToUDPAddrPort([]byte(fmt.Sprintf("%d:%s", src.Port(), buf[:n])), src)
		}
	}()
	return c
}

func tcpEcho(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln
}

func listenUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// roundTrip sends msg from a fresh socket to dst and returns the reply.
func roundTrip(t *testing.T, sock *net.UDPConn, dst net.Addr, msg string) string {
	t.Helper()
	buf := make([]byte, 2048)
	for range 20 { // first packets may race tunnel setup
		if _, err := sock.WriteTo([]byte(msg), dst); err != nil {
			t.Fatal(err)
		}
		sock.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := sock.ReadFrom(buf)
		if err == nil {
			return string(buf[:n])
		}
	}
	t.Fatalf("no reply to %q", msg)
	return ""
}

func checkDistinctFlows(t *testing.T, fwd net.Addr, a, b *net.UDPConn) {
	t.Helper()
	ra := roundTrip(t, a, fwd, "a")
	rb := roundTrip(t, b, fwd, "b")
	pa, ma, _ := strings.Cut(ra, ":")
	pb, mb, _ := strings.Cut(rb, ":")
	if ma != "a" || mb != "b" {
		t.Fatalf("replies crossed: a got %q, b got %q", ra, rb)
	}
	if pa == pb {
		t.Fatalf("both local senders reached the far end from the same port %s", pa)
	}
	// The same sender must keep its far-end identity.
	if again := roundTrip(t, a, fwd, "a"); again != ra {
		t.Fatalf("sender a remapped: %q then %q", ra, again)
	}
}

func TestUDPForwarderDemux(t *testing.T) {
	echo := udpEcho(t)
	local := listenUDP(t)
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) {
			return net.DialUDP("udp", nil, echo.LocalAddr().(*net.UDPAddr))
		},
		Logf: t.Logf,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go u.Serve(ctx)

	checkDistinctFlows(t, local.LocalAddr(), listenUDP(t), listenUDP(t))
	if n := u.Flows(); n != 2 {
		t.Errorf("Flows() = %d, want 2", n)
	}
}

func TestUDPForwarderIdle(t *testing.T) {
	echo := udpEcho(t)
	local := listenUDP(t)
	var mu sync.Mutex
	dials := 0
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) {
			mu.Lock()
			dials++
			mu.Unlock()
			return net.DialUDP("udp", nil, echo.LocalAddr().(*net.UDPAddr))
		},
		IdleTimeout: 200 * time.Millisecond,
		Logf:        t.Logf,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go u.Serve(ctx)

	sock := listenUDP(t)
	roundTrip(t, sock, local.LocalAddr(), "x")
	deadline := time.Now().Add(3 * time.Second)
	for u.Flows() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("idle flow not reaped")
		}
		time.Sleep(20 * time.Millisecond)
	}
	roundTrip(t, sock, local.LocalAddr(), "y")
	mu.Lock()
	defer mu.Unlock()
	if dials != 2 {
		t.Errorf("dials = %d, want 2 (one per flow lifetime)", dials)
	}
}

// TestEndToEnd runs host and join halves through a real tailcat tunnel over
// a local DERP relay.
func TestEndToEnd(t *testing.T) {
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	reg := dm.Regions[1]
	if reg == nil {
		t.Fatal("no region 1 in derp map")
	}

	udpTarget := udpEcho(t)
	tcpTarget := tcpEcho(t)
	udpPort := uint16(udpTarget.LocalAddr().(*net.UDPAddr).Port)
	tcpPort := uint16(tcpTarget.Addr().(*net.TCPAddr).Port)

	// Admit lets the client in until kicked, and records who it is.
	var kicked atomic.Bool
	var client atomic.Value
	h := &HostTarget{Addr: loopback, TCPPorts: []uint16{tcpPort}, UDPPorts: []uint16{udpPort}, Logf: t.Logf,
		Admit: func(k key.NodePublic) bool {
			client.Store(k)
			return !kicked.Load()
		}}
	s := &tailcat.Server{Region: reg, Logf: func(string, ...any) {}}
	h.Peer = s.PeerKey
	h.Configure(s)
	// Count hook calls for unshared ports: the packet filter should stop
	// them before they ever reach a handler.
	var strays atomic.Int32
	onTCP, onUDP := s.OnTCP, s.OnUDP
	s.OnTCP = func(p uint16) func(net.Conn) {
		if p != tcpPort {
			strays.Add(1)
		}
		return onTCP(p)
	}
	s.OnUDP = func(p uint16) func(tailcat.ConnPacketConn) {
		if p != udpPort {
			strays.Add(1)
		}
		return onUDP(p)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	c := &tailcat.Client{Server: s.TailcatAddr(), Logf: func(string, ...any) {}}
	t.Cleanup(func() { c.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// TCP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go ServeTCP(ctx, ln, func(ctx context.Context) (net.Conn, error) { return c.DialTCPPort(ctx, tcpPort) }, t.Logf)
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(conn, "GET /fika"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("GET /fika"))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("tcp read: %v", err)
	}
	if string(got) != "GET /fika" {
		t.Fatalf("tcp echo = %q", got)
	}

	// Unshared port is refused by the host.
	if f := h.OnTCP(tcpPort + 1); f != nil {
		t.Error("OnTCP accepted an unshared port")
	}

	// UDP, including per-sender flow separation through the tunnel.
	local := listenUDP(t)
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) { return c.DialUDPPort(ctx, udpPort) },
		Logf: t.Logf,
	}
	go u.Serve(ctx)
	checkDistinctFlows(t, local.LocalAddr(), listenUDP(t), listenUDP(t))

	// A max-size datagram survives intact.
	big := strings.Repeat("z", tailcat.MaxUDPPayload-16)
	if r := roundTrip(t, listenUDP(t), local.LocalAddr(), big); !strings.HasSuffix(r, big) {
		t.Fatalf("large datagram mangled (%d bytes back)", len(r))
	}

	// A reply too big for the tunnel (the echo adds a "port:" prefix to a
	// datagram that just fits) is dropped and counted on the host side,
	// not lost silently inside the tunnel.
	sock := listenUDP(t)
	deadline := time.Now().Add(10 * time.Second)
	for h.Oversize() == 0 && time.Now().Before(deadline) {
		// Resend: the first packet on a new flow may race its setup.
		sock.WriteTo([]byte(strings.Repeat("y", maxPayload)), local.LocalAddr())
		time.Sleep(100 * time.Millisecond)
	}
	if h.Oversize() == 0 {
		t.Fatal("oversize reply from the game server wasn't counted on the host")
	}

	// Unshared ports are dropped by the tunnel's packet filter.
	dctx, dcancel := context.WithTimeout(ctx, 2*time.Second)
	defer dcancel()
	if tc, err := c.DialTCPPort(dctx, tcpPort+1); err == nil {
		tc.Close()
		t.Error("dial to unshared TCP port succeeded")
	}
	if uc, err := c.DialUDPPort(ctx, udpPort+1); err == nil {
		uc.Write([]byte("probe"))
		uc.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := uc.Read(make([]byte, 64)); err == nil {
			t.Error("unshared UDP port answered")
		}
		uc.Close()
	}
	if n := strays.Load(); n != 0 {
		t.Errorf("%d probes to unshared ports reached the handlers; packet filter not applied", n)
	}

	// A kick closes what the client has open, and refuses anything new.
	k, _ := client.Load().(key.NodePublic)
	if k.IsZero() {
		t.Fatal("Admit never asked about the client")
	}
	kicked.Store(true)
	if !h.ClosePeer(k) {
		t.Fatal("ClosePeer found nothing open")
	}
	closedSoon := func(c net.Conn, what string) {
		t.Helper()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		_, err := c.Read(make([]byte, 1))
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("%s: read = %v, want it closed", what, err)
		}
	}
	closedSoon(conn, "the kicked client's TCP connection")
	tcpRefused, udpRefused := h.Refused()
	again, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	io.WriteString(again, "GET /fika")
	closedSoon(again, "a new TCP connection from the kicked client")
	if n, _ := h.Refused(); n <= tcpRefused {
		t.Fatal("the refused TCP connection wasn't counted")
	}
	late := listenUDP(t)
	late.SetReadDeadline(time.Now().Add(2 * time.Second))
	for range 5 {
		late.WriteTo([]byte("late"), local.LocalAddr())
	}
	if _, _, err := late.ReadFrom(make([]byte, 64)); err == nil {
		t.Fatal("a kicked client's UDP reached the game server")
	}
	if _, n := h.Refused(); n <= udpRefused {
		t.Fatal("the refused UDP wasn't counted")
	}
}

// fakeConn is an io.Closer that records being closed.
type fakeConn struct{ closed atomic.Bool }

func (c *fakeConn) Close() error { c.closed.Store(true); return nil }

// The limits cap each client and all of them together, a release makes
// room, a quiet flow makes room for a new one, and ClosePeer and
// CloseUnadmitted close what a client has open.
func TestHostLimits(t *testing.T) {
	a, b := key.NewNode().Public(), key.NewNode().Public()
	addrA, addrB := &net.TCPAddr{Port: 1}, &net.TCPAddr{Port: 2}
	var blocked sync.Map
	h := &HostTarget{
		Peer: func(r net.Addr) (key.NodePublic, bool) {
			switch r {
			case addrA:
				return a, true
			case addrB:
				return b, true
			}
			return key.NodePublic{}, false
		},
		Admit:  func(k key.NodePublic) bool { _, no := blocked.Load(k); return !no },
		Limits: Limits{TCPPerPeer: 2, TCP: 3, UDPPerPeer: 1, UDP: 2},
	}
	admit := func(r net.Addr, udp bool) (*fakeConn, *link, func(), bool) {
		c := &fakeConn{}
		l := newLink(c)
		release, ok := h.admit(l, r, udp)
		return c, l, release, ok
	}

	if _, _, _, ok := admit(&net.TCPAddr{Port: 3}, false); ok {
		t.Fatal("a connection from an unknown client was admitted")
	}
	a1, _, releaseA1, ok1 := admit(addrA, false)
	_, _, _, ok2 := admit(addrA, false)
	if !ok1 || !ok2 {
		t.Fatal("a client's first connections were refused")
	}
	if _, _, _, ok := admit(addrA, false); ok {
		t.Fatal("a client went past its own limit")
	}
	if _, _, _, ok := admit(addrB, false); !ok {
		t.Fatal("another client was refused below the limits")
	}
	if _, _, _, ok := admit(addrB, false); ok {
		t.Fatal("clients went past the limit for all of them")
	}
	releaseA1()
	if _, _, _, ok := admit(addrB, false); !ok {
		t.Fatal("a closed connection didn't make room")
	}
	if a1.closed.Load() {
		t.Fatal("a released connection was closed")
	}
	if tcp, udp := h.Refused(); tcp != 3 || udp != 0 {
		t.Fatalf("Refused = %d, %d; want 3, 0", tcp, udp)
	}

	// A client at its UDP limit: a new flow waits for the old one to go
	// quiet, then replaces it.
	defer func(d time.Duration) { flowIdleEvict = d }(flowIdleEvict)
	flowIdleEvict = time.Hour
	flow, _, _, ok := admit(addrA, true)
	if !ok {
		t.Fatal("a UDP flow was refused below its limit")
	}
	if _, _, _, ok := admit(addrA, true); ok {
		t.Fatal("a busy flow was replaced")
	}
	flowIdleEvict = 0
	flow2, _, _, ok := admit(addrA, true)
	if !ok {
		t.Fatal("a quiet flow didn't make room")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !flow.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !flow.closed.Load() {
		t.Fatal("the replaced flow wasn't closed")
	}
	if _, _, _, ok := admit(addrB, true); !ok {
		t.Fatal("the replaced flow still counted for all clients")
	}
	if _, udp := h.Refused(); udp != 1 {
		t.Fatalf("%d UDP refusals, want 1", udp)
	}

	if !h.ClosePeer(a) || !flow2.closed.Load() {
		t.Fatal("ClosePeer didn't close a's flow")
	}
	if h.ClosePeer(key.NewNode().Public()) {
		t.Fatal("ClosePeer closed something for a stranger")
	}

	blocked.Store(b, true)
	h.CloseUnadmitted()
	h.mu.Lock()
	for l := range h.open[b].tcp {
		if !l.cs[0].(*fakeConn).closed.Load() {
			t.Error("CloseUnadmitted left a blocked client's connection open")
		}
	}
	h.mu.Unlock()
	if _, _, _, ok := admit(addrB, false); ok {
		t.Fatal("a blocked client opened a connection")
	}

	// A client refused at the limit for everyone leaves nothing behind.
	full := &HostTarget{Peer: h.Peer, Limits: Limits{TCP: 1}}
	if _, ok := full.admit(newLink(&fakeConn{}), addrA, false); !ok {
		t.Fatal("refused below the limit")
	}
	if _, ok := full.admit(newLink(&fakeConn{}), addrB, false); ok {
		t.Fatal("admitted past the limit")
	}
	if _, ok := full.open[b]; ok {
		t.Fatal("a refused client left an entry")
	}

	// Without Peer, nothing is checked or counted.
	free := &HostTarget{Limits: Limits{TCPPerPeer: 1, TCP: 1}}
	for range 3 {
		if _, ok := free.admit(newLink(&fakeConn{}), addrA, false); !ok {
			t.Fatal("a HostTarget without Peer refused a connection")
		}
	}
}

// flakyListener fails Accept with a passing error, then accepts, then is
// closed.
type flakyListener struct {
	net.Listener
	fails atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.fails.Add(1) <= 2 {
		return nil, errors.New("too many open files")
	}
	return l.Listener.Accept()
}

// ServeTCP keeps serving after an Accept error that passes.
func TestServeTCPRetriesAccept(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	echo := tcpEcho(t)
	served := make(chan error, 1)
	go func() {
		served <- ServeTCP(t.Context(), &flakyListener{Listener: ln}, func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo.Addr().String())
		}, t.Logf)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	io.WriteString(c, "hi")
	got := make([]byte, 2)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "hi" {
		t.Fatalf("after Accept errors: %q, %v", got, err)
	}
	ln.Close()
	select {
	case err := <-served:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("ServeTCP = %v after the listener closed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeTCP didn't return when its listener closed")
	}
}

// Closing Conn without cancelling ctx must still cancel active UDP flows
// promptly instead of leaking them until IdleTimeout or redialing.
func TestUDPForwarderConnCloseCancelsFlows(t *testing.T) {
	local := listenUDP(t)
	var dials atomic.Int32
	peerClosed := make(chan struct{}, 1)
	u := &UDPForwarder{
		Conn:        local,
		IdleTimeout: time.Hour,
		Dial: func(ctx context.Context) (net.Conn, error) {
			dials.Add(1)
			a, b := net.Pipe()
			go func() {
				buf := make([]byte, 64)
				for {
					if _, err := b.Read(buf); err != nil {
						b.Close()
						select {
						case peerClosed <- struct{}{}:
						default:
						}
						return
					}
				}
			}()
			return a, nil
		},
		Logf: t.Logf,
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- u.Serve(t.Context()) }()

	sender := listenUDP(t)
	if _, err := sender.WriteTo([]byte("hi"), local.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for dials.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if dials.Load() != 1 {
		t.Fatalf("dials = %d, want 1", dials.Load())
	}

	// Close Conn while t.Context() is still active.
	local.Close()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after Conn.Close")
	}
	select {
	case <-peerClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("active flow tunnel connection was not closed after Conn.Close")
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("dials after Conn.Close = %d, want 1", n)
	}
}
