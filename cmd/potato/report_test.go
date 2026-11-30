package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thevariableK/literate-octo-potato/internal/forward"
)

type fakeStats struct {
	mu sync.Mutex
	s  forward.Stats
}

func (f *fakeStats) Stats() forward.Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.s
}

func (f *fakeStats) set(s forward.Stats) {
	f.mu.Lock()
	f.s = s
	f.mu.Unlock()
}

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestReportUDPOnlyOnProblems(t *testing.T) {
	var out syncBuf
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	old := udpReportEvery
	udpReportEvery = 20 * time.Millisecond
	t.Cleanup(func() { udpReportEvery = old })

	f := &fakeStats{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { reportUDP(ctx, 25565, f); close(done) }()

	f.set(forward.Stats{Sent: 100, Received: 100}) // healthy traffic
	time.Sleep(70 * time.Millisecond)
	if s := out.String(); s != "" {
		t.Fatalf("logged during a healthy interval: %q", s)
	}
	f.set(forward.Stats{Sent: 200, Received: 190, Oversize: 4})
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "4 too big") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s := out.String(); !strings.Contains(s, "udp 25565") || !strings.Contains(s, "4 too big") {
		t.Fatalf("problem not reported: %q", s)
	}
	cancel()
	<-done
}

func TestPlainDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Minute:      "minute",
		5 * time.Minute:  "5 minutes",
		30 * time.Second: "30s",
	} {
		if got := plainDuration(d); got != want {
			t.Errorf("plainDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
