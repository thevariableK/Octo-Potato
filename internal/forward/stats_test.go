package forward

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOversizeDroppedAndCounted(t *testing.T) {
	echo := udpEcho(t)
	local := listenUDP(t)
	var warned atomic.Int32
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) {
			return net.DialUDP("udp", nil, echo.LocalAddr().(*net.UDPAddr))
		},
		Logf: func(f string, a ...any) {
			if strings.Contains(f, "%s") && len(a) == 2 && strings.Contains(a[1].(string), "at most 1232") {
				warned.Add(1)
			}
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go u.Serve(ctx)

	sock := listenUDP(t)
	roundTrip(t, sock, local.LocalAddr(), strings.Repeat("a", maxPayload-16)) // fits
	for range 3 {
		sock.WriteTo(make([]byte, maxPayload+1), local.LocalAddr())
	}
	deadline := time.Now().Add(2 * time.Second)
	for u.Stats().Oversize < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	st := u.Stats()
	if st.Oversize != 3 {
		t.Fatalf("Oversize = %d, want 3", st.Oversize)
	}
	if st.Sent < 1 || st.Received < 1 {
		t.Fatalf("the packet that fits wasn't counted: %+v", st)
	}
	if warned.Load() != 1 {
		t.Fatalf("oversize warning logged %d times, want once", warned.Load())
	}
}

func TestDialBackoff(t *testing.T) {
	local := listenUDP(t)
	var dials atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	echo := udpEcho(t)
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) {
			dials.Add(1)
			if fail.Load() {
				return nil, errors.New("tunnel down")
			}
			return net.DialUDP("udp", nil, echo.LocalAddr().(*net.UDPAddr))
		},
		Logf: func(string, ...any) {},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go u.Serve(ctx)

	// A game sending fast while the tunnel can't open must not cause a
	// dial per packet.
	sock := listenUDP(t)
	for range 200 {
		sock.WriteTo([]byte("x"), local.LocalAddr())
		time.Sleep(time.Millisecond)
	}
	st := u.Stats()
	if n := dials.Load(); n > 5 {
		t.Fatalf("%d dials for 200 packets during an outage; backoff not applied", n)
	}
	if st.DialFailures == 0 || st.BackoffDrops == 0 {
		t.Fatalf("failures/backoff drops not counted: %+v", st)
	}
	if !st.Problems() || !strings.Contains(st.String(), "tunnel retrying") {
		t.Fatalf("String() = %q", st)
	}

	// Once the tunnel works again, traffic resumes after the backoff.
	fail.Store(false)
	roundTrip(t, sock, local.LocalAddr(), "back")
}

func TestQueueDropsCounted(t *testing.T) {
	local := listenUDP(t)
	release := make(chan struct{})
	echo := udpEcho(t)
	u := &UDPForwarder{
		Conn: local,
		Dial: func(ctx context.Context) (net.Conn, error) {
			<-release // tunnel flow slow to open
			return net.DialUDP("udp", nil, echo.LocalAddr().(*net.UDPAddr))
		},
		Logf: func(string, ...any) {},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go u.Serve(ctx)
	sock := listenUDP(t)
	for range queueLen + 50 {
		sock.WriteTo([]byte("x"), local.LocalAddr())
	}
	deadline := time.Now().Add(2 * time.Second)
	for u.Stats().QueueDrops == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	if u.Stats().QueueDrops == 0 {
		t.Fatal("queue overflow not counted")
	}
}

func TestStatsSub(t *testing.T) {
	a := Stats{Sent: 10, Oversize: 1, Flows: 2}
	b := Stats{Sent: 25, Oversize: 1, QueueDrops: 3, Flows: 1}
	d := b.Sub(a)
	if d.Sent != 15 || d.Oversize != 0 || d.QueueDrops != 3 || d.Flows != 1 {
		t.Fatalf("Sub = %+v", d)
	}
	if (Stats{Sent: 5}).Problems() {
		t.Error("a clean interval reported problems")
	}
}
