package main

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

var lo = netip.MustParseAddr("127.0.0.1")

func TestReservePortsReleasesOnFailure(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := uint16(busy.Addr().(*net.TCPAddr).Port)
	free := freePort(t)

	_, err = reservePorts(lo, []uint16{free, busyPort}, nil)
	if err == nil || !strings.Contains(err.Error(), "TCP port") || !strings.Contains(err.Error(), itoa(busyPort)) {
		t.Fatalf("err = %v; want it to name TCP port %d", err, busyPort)
	}
	// The port reserved before the failure was released.
	ln, err := net.Listen("tcp", netip.AddrPortFrom(lo, free).String())
	if err != nil {
		t.Fatalf("earlier reservation leaked: %v", err)
	}
	ln.Close()
}

func TestReservePortsUDPAndSharedNumbers(t *testing.T) {
	p := freePort(t)
	// TCP and UDP may use the same number.
	r, err := reservePorts(lo, []uint16{p}, []uint16{p})
	if err != nil {
		t.Fatal(err)
	}
	// A second reservation of the same UDP port fails, naming UDP.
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

// A busy local port fails the join before it starts waiting for the host.
func TestJoinFailsFastOnBusyPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := itoa(uint16(busy.Addr().(*net.TCPAddr).Port))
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

func itoa(p uint16) string { return netip.AddrPortFrom(lo, p).String()[len("127.0.0.1:"):] }
