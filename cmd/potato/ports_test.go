package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

var lo = netip.MustParseAddr("127.0.0.1")

// freePorts returns n distinct port numbers free for both TCP and UDP
// right now. Another process could still take one before the test binds
// it, so callers treat an unexpected "in use" as a reason to retry.
//
// Windows reserves port ranges per protocol (e.g. for Hyper-V), so a
// number the OS hands out for one protocol may be excluded for the other;
// both orders are tried, and the test is skipped if none works.
func freePorts(t *testing.T, n int) []uint16 {
	t.Helper()
	var out []uint16
	for tries := 0; len(out) < n && tries < 200; tries++ {
		var p uint16
		var ok bool
		if tries%2 == 0 {
			uc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			p = uint16(uc.LocalAddr().(*net.UDPAddr).Port)
			ln, err := net.Listen("tcp", netip.AddrPortFrom(lo, p).String())
			ok = err == nil
			if ok {
				ln.Close()
			}
			uc.Close()
		} else {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			p = uint16(ln.Addr().(*net.TCPAddr).Port)
			uc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(lo, p)))
			ok = err == nil
			if ok {
				uc.Close()
			}
			ln.Close()
		}
		if ok && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) < n {
		t.Skip("couldn't find a port number free for both TCP and UDP on this machine")
	}
	return out
}

// freeTCPPort returns a TCP port free right now.
func freeTCPPort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

func TestReservePortsReleasesOnFailure(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := uint16(busy.Addr().(*net.TCPAddr).Port)
	free := freeTCPPort(t)

	_, err = reservePorts(lo, []uint16{free, busyPort}, nil)
	if err == nil || !strings.Contains(err.Error(), "TCP port "+strconv.Itoa(int(busyPort))) || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("err = %v; want TCP port %d named as in use", err, busyPort)
	}
	// The port reserved before the failure was released.
	ln, err := net.Listen("tcp", netip.AddrPortFrom(lo, free).String())
	if err != nil {
		t.Fatalf("earlier reservation leaked: %v", err)
	}
	ln.Close()
}

func TestReservePortsUDPAndSharedNumbers(t *testing.T) {
	p := freePorts(t, 1)[0]
	// TCP and UDP may use the same number.
	r, err := reservePorts(lo, []uint16{p}, []uint16{p})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reservePorts(lo, nil, []uint16{p}); err == nil || !strings.Contains(err.Error(), "UDP port") {
		t.Fatalf("err = %v", err)
	}
	r.closeUnused()
	r2, err := reservePorts(lo, []uint16{p}, []uint16{p})
	if err != nil {
		t.Fatalf("closeUnused didn't release: %v", err)
	}
	r2.take()
	r2.closeUnused() // taken: must not close
	if _, err := reservePorts(lo, []uint16{p}, nil); err == nil {
		t.Fatal("closeUnused closed sockets after take")
	}
	r2.close()
}

func TestBindErrorWording(t *testing.T) {
	// An address that isn't this machine's is not "in use".
	_, err := reservePorts(netip.MustParseAddr("203.0.113.7"), []uint16{6969}, nil)
	if err == nil || strings.Contains(err.Error(), "already in use") || !strings.Contains(err.Error(), "can't listen on TCP port 6969") {
		t.Fatalf("err = %v", err)
	}
	// Either refusal names the port for programs.
	var ce *codedError
	if !errors.As(err, &ce) || ce.Code != "port-unavailable" || ce.Details != (stream.LocalPort{Proto: "tcp", Port: 6969, Bind: "203.0.113.7"}) {
		t.Fatalf("err = %#v", err)
	}
}

// Before the tunnel is up, early connections are closed at once and early
// UDP is discarded; after take, the sockets work normally and nothing
// stale is left queued.
func TestReservationTurnsTrafficAwayUntilTaken(t *testing.T) {
	p := freePorts(t, 1)[0]
	r, err := reservePorts(lo, []uint16{p}, []uint16{p})
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	addr := netip.AddrPortFrom(lo, p).String()

	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("early connection got data")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("early connection hung instead of being closed")
	}
	c.Close()

	sender, _ := net.Dial("udp", addr)
	defer sender.Close()
	sender.Write([]byte("stale"))
	time.Sleep(50 * time.Millisecond)

	tcpLns, udpConns := r.take()
	// UDP: the stale datagram is gone; a fresh one arrives.
	sender.Write([]byte("fresh"))
	udpConns[0].SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	n, _, err := udpConns[0].ReadFrom(buf)
	if err != nil || string(buf[:n]) != "fresh" {
		t.Fatalf("after take: %q, %v; want only the fresh datagram", buf[:n], err)
	}
	// TCP: the listener accepts normally now.
	go func() {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
		}
	}()
	tcpLns[0].(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	if c, err := tcpLns[0].Accept(); err != nil {
		t.Fatalf("listener broken after take: %v", err)
	} else {
		c.Close()
	}
}

// A busy local port fails the join before it starts waiting for the host.
func TestJoinFailsFastOnBusyPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	link, _ := testInvite(t) // a host that doesn't exist: waiting would hang
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	t0 := time.Now()
	err = runJoin(ctx, []string{"-tcp", port, "-udp", "", "-key-file", "", "-spt", "off", link})
	if err == nil || !strings.Contains(err.Error(), "TCP port "+port) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("took %v; the busy port should be reported before waiting for the host", time.Since(t0))
	}
}

func TestPickBackend(t *testing.T) {
	tcp := []uint16{8080, 6969}
	if b, err := pickBackend(0, tcp); err != nil || b != 8080 {
		t.Errorf("default = %d, %v", b, err)
	}
	if b, err := pickBackend(6969, tcp); err != nil || b != 6969 {
		t.Errorf("explicit = %d, %v", b, err)
	}
	for _, bad := range []uint{7000, 70000} {
		if _, err := pickBackend(bad, tcp); err == nil {
			t.Errorf("-backend %d accepted", bad)
		}
	}
	if b, err := pickBackend(0, nil); err != nil || b != 0 {
		t.Errorf("no TCP = %d, %v", b, err)
	}
}

// A sentence names only the protocols with ports.
func TestPortsPhrase(t *testing.T) {
	for _, c := range []struct {
		tcp, udp []uint16
		want     string
	}{
		{[]uint16{7777}, []uint16{7777}, "TCP 7777 and UDP 7777"},
		{nil, []uint16{34197}, "UDP 34197"},
		{[]uint16{8096, 8920}, nil, "TCP 8096,8920"},
		{nil, nil, "no ports"},
	} {
		if got := portsPhrase(c.tcp, c.udp); got != c.want {
			t.Errorf("portsPhrase(%v, %v) = %q, want %q", c.tcp, c.udp, got, c.want)
		}
	}
}
