package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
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
	reported := map[uint16]string{}
	report := func(p uint16, problem string) { reported[p] = problem }
	got := checkReady(context.Background(), r.logf, report, loopback, []uint16{up, down}, "Jellyfin")
	if len(got) != 1 || got[0] != down {
		t.Fatalf("watching %v, want [%d]", got, down)
	}
	// The event stream hears about every port, the open one included.
	if p, ok := reported[up]; !ok || p != "" || !strings.Contains(reported[down], "connection refused") {
		t.Errorf("reported %v", reported)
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
		watchReady(ctx, r.logf, nil, loopback, []uint16{p}, 20*time.Millisecond)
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
		watchReady(ctx, t.Logf, nil, loopback, []uint16{p}, 10*time.Millisecond)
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

func TestCheckReadyQuietAfterExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var r logRecorder
	if got := checkReady(ctx, r.logf, nil, loopback, []uint16{freePort(t)}, "your server"); got != nil {
		t.Errorf("watching %v after the host exited", got)
	}
	if log := r.all(); log != "" {
		t.Errorf("logged after the host exited: %q", log)
	}
}

func TestDialProblem(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"timeout": {&net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}, "no answer within 2s"},
		"os reason only": {
			&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connectex", errors.New("no route"))},
			"no route",
		},
	} {
		if got := dialProblem(tc.err, 2*time.Second); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
