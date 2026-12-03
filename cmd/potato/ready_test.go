package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

var loopback = netip.MustParseAddr("127.0.0.1")

// freePort returns a loopback TCP port nothing listens on.
func freePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := uint16(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	return p
}

// logRecorder collects log lines from several goroutines.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *logRecorder) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}

func (r *logRecorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

func TestCheckReadyNamesTargetAndError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	up, down := uint16(ln.Addr().(*net.TCPAddr).Port), freePort(t)

	var r logRecorder
	got := checkReady(r.logf, loopback, []uint16{up, down}, "Jellyfin")
	if len(got) != 1 || got[0] != down {
		t.Fatalf("watching %v, want [%d]", got, down)
	}
	log := r.all()
	for _, want := range []string{
		fmt.Sprintf("tcp %d: can't connect to 127.0.0.1:%d", down, down),
		"connection refused",
		"until Jellyfin accepts connections",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log %q lacks %q", log, want)
		}
	}
	// A port that accepts a connection gets no message: that alone doesn't
	// show the app is ready.
	if strings.Contains(log, fmt.Sprint(up)) {
		t.Errorf("log mentions the listening port: %q", log)
	}
}

func TestWatchReadyReportsWhenAPortComesUp(t *testing.T) {
	p := freePort(t)
	var r logRecorder
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		watchReady(ctx, r.logf, loopback, []uint16{p}, 20*time.Millisecond)
		close(done)
	}()

	time.Sleep(60 * time.Millisecond)
	if log := r.all(); log != "" {
		t.Fatalf("logged before the port came up: %q", log)
	}
	ln, err := net.Listen("tcp", netip.AddrPortFrom(loopback, p).String())
	if err != nil {
		t.Skipf("port %d was taken meanwhile: %v", p, err)
	}
	defer ln.Close()
	select {
	case <-done: // it stops once every port is up
	case <-time.After(5 * time.Second):
		t.Fatal("watchReady didn't notice the port came up")
	}
	want := fmt.Sprintf("tcp %d: 127.0.0.1:%d now accepts connections.", p, p)
	if log := r.all(); log != want {
		t.Errorf("log %q, want %q", log, want)
	}
}

func TestWatchReadyStopsWithContext(t *testing.T) {
	p := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchReady(ctx, t.Logf, loopback, []uint16{p}, 10*time.Millisecond)
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watchReady kept running after its context ended")
	}
}

func TestDialProblemTimeout(t *testing.T) {
	err := &net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}
	if got := dialProblem(err, 2*time.Second); got != "no answer within 2s" {
		t.Errorf("got %q", got)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
