package main

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// Every state carries a number in the order it was taken, so the page
// and the tray can drop one that arrives late.
func TestStateSeqIncreases(t *testing.T) {
	var seen []int64
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, EmitState: func(st UIState) { seen = append(seen, st.Seq) }})
	first := s.State().Seq
	s.PresentInvite(appLink(t, "factorio", nil, []uint16{34197}))
	s.PresentInvite(appLink(t, "factorio", nil, []uint16{34197}))
	if len(seen) != 2 || seen[0] <= first || seen[1] <= seen[0] {
		t.Fatalf("seqs %d then %v, want increasing", first, seen)
	}
}

// A link clicked again, with the same text, still counts as a new click.
func TestSameLinkAgain(t *testing.T) {
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}})
	link := appLink(t, "factorio", nil, []uint16{34197})
	s.PresentInvite(link)
	a := s.State().InviteSeq
	s.PresentInvite(link)
	if b := s.State().InviteSeq; b <= a {
		t.Fatalf("InviteSeq %d then %d", a, b)
	}
}

// Once the window is closing, nothing new starts: it would outlive it.
func TestNoStartWhileClosing(t *testing.T) {
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}})
	if err := s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); !errors.Is(err, errClosing) {
		t.Fatalf("StartJoin = %v, want errClosing", err)
	}
	if err := s.startHost(HostOptions{Share: "x"}, false); !errors.Is(err, errClosing) {
		t.Fatalf("startHost = %v, want errClosing", err)
	}
}

// A potato that stops reading its commands is stopped, not waited on.
func TestSendTimesOut(t *testing.T) {
	defer func(d time.Duration) { sendTimeout = d }(sendTimeout)
	sendTimeout = 50 * time.Millisecond
	pr, pw := io.Pipe()
	defer pr.Close()
	stopped := make(chan struct{})
	var once sync.Once
	p := &cliProcess{stdin: pw, stop: func() { once.Do(func() { close(stopped); pw.Close() }) }}
	if err := p.Send(stream.Command{ID: "1", Line: "list"}); err == nil {
		t.Fatal("Send to a potato that doesn't read succeeded")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck potato wasn't stopped")
	}
	// Stopping freed the stuck write: the next Send fails at once instead
	// of waiting behind it.
	start := time.Now()
	if err := p.Send(stream.Command{ID: "2", Line: "list"}); err == nil {
		t.Fatal("Send to a stopped potato succeeded")
	}
	if time.Since(start) >= sendTimeout {
		t.Fatal("Send waited behind the stuck write")
	}
}

// Waiting for another compatibility check gives up with its context.
func TestCompatWaitHonoursContext(t *testing.T) {
	c := &compatCheck{run: make(chan struct{}, 1)}
	c.run <- struct{}{} // a check that doesn't end
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.ensure(ctx, "potato.exe", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ensure = %v, want the context's error", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("ensure waited past its context")
	}
}
