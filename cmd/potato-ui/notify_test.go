package main

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

type fakeNotifier struct {
	mu   sync.Mutex
	sent []string
	err  error
	// entered, if set, hears of each call, which then waits for release.
	entered chan struct{}
	release chan struct{}
}

func (n *fakeNotifier) Notify(title, body string) error {
	if n.entered != nil {
		n.entered <- struct{}{}
		<-n.release
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, title+" / "+body)
	return n.err
}

// hostEventSettled delivers a host event and waits for any announcement
// it queued to be shown.
func hostEventSettled(t *testing.T, r *fakeRunner, s *PotatoService, ev any) {
	t.Helper()
	r.hostEvent(ev)
	waitFor(t, "notices shown", func() bool {
		s.noticeMu.Lock()
		defer s.noticeMu.Unlock()
		return !s.noticeBusy
	})
}

func (n *fakeNotifier) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.sent)
}

func waitingGuests(ids ...string) *stream.Guests {
	g := &stream.Guests{Type: stream.TypeGuests, Guests: []stream.Guest{
		{ID: "ffff000000", Name: "Alice", Status: stream.GuestAllowed},
	}}
	for _, id := range ids {
		g.Guests = append(g.Guests, stream.Guest{ID: id, Name: "Mallory", Status: stream.GuestPending})
	}
	return g
}

// A friend's request is announced once a run, however often the guest
// list repeats it; the announcement says how many wait, never who, and
// a new run announces again.
func TestPendingNotifications(t *testing.T) {
	r := &fakeRunner{}
	n := &fakeNotifier{}
	s := NewPotatoService(Dependencies{Runner: r, Notifier: n})
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	hostEventSettled(t, r, s, waitingGuests())
	hostEventSettled(t, r, s, waitingGuests("aaaa111111"))
	hostEventSettled(t, r, s, waitingGuests("aaaa111111"))
	hostEventSettled(t, r, s, waitingGuests("aaaa111111", "bbbb222222"))
	// Answered, then asking again in the same run: already announced.
	hostEventSettled(t, r, s, waitingGuests())
	hostEventSettled(t, r, s, waitingGuests("aaaa111111"))
	want := []string{
		"A friend is waiting to join / Open Potato to allow or deny.",
		"2 friends are waiting to join / Open Potato to allow or deny.",
	}
	if got := n.all(); !slices.Equal(got, want) {
		t.Fatalf("notifications:\n got %q\nwant %q", got, want)
	}
	for _, text := range n.all() {
		if strings.Contains(text, "Mallory") || strings.Contains(text, "aaaa") {
			t.Fatalf("a notification names the friend: %q", text)
		}
	}
	if got := s.State().PendingFriends; !slices.Equal(got, []string{"aaaa111111"}) {
		t.Fatalf("pending: %v", got)
	}

	s.StopHost(s.State().Host.Run)
	r.hostProc.waitCh <- errors.New("killed")
	waitFor(t, "host idle", func() bool { return s.State().Host.Phase == PhaseIdle })
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	hostEventSettled(t, r, s, waitingGuests("aaaa111111"))
	if got := n.all(); len(got) != 3 || got[2] != want[0] {
		t.Fatalf("the next run: %q", got)
	}

	// Nothing is announced while the window closes.
	s.closing.Store(true)
	hostEventSettled(t, r, s, waitingGuests("aaaa111111", "cccc333333"))
	if got := len(n.all()); got != 3 {
		t.Fatalf("%d notifications after closing, want 3", got)
	}
}

// Showing a notification doesn't hold up the run's events, and those
// that queue up meanwhile come down to the latest count.
func TestPendingNotificationWaits(t *testing.T) {
	r := &fakeRunner{}
	n := &fakeNotifier{entered: make(chan struct{}), release: make(chan struct{})}
	s := NewPotatoService(Dependencies{Runner: r, Notifier: n})
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	r.hostEvent(waitingGuests("aaaa111111"))
	<-n.entered
	r.hostEvent(waitingGuests("aaaa111111", "bbbb222222"))
	r.hostEvent(waitingGuests("aaaa111111", "bbbb222222", "cccc333333"))
	if got := len(s.State().PendingFriends); got != 3 {
		t.Fatalf("%d pending while a notification shows, want 3", got)
	}
	n.release <- struct{}{}
	<-n.entered
	n.release <- struct{}{}
	waitFor(t, "notices shown", func() bool {
		s.noticeMu.Lock()
		defer s.noticeMu.Unlock()
		return !s.noticeBusy
	})
	want := []string{
		"A friend is waiting to join / Open Potato to allow or deny.",
		"3 friends are waiting to join / Open Potato to allow or deny.",
	}
	if got := n.all(); !slices.Equal(got, want) {
		t.Fatalf("notifications:\n got %q\nwant %q", got, want)
	}
}

// A notification that can't be shown is logged once a run, without its
// error; the window lists the request anyway.
func TestPendingNotificationFails(t *testing.T) {
	r := &fakeRunner{}
	n := &fakeNotifier{err: errors.New(`toast failed: ` + "C:\\" + `Users` + "\\someone\\icon.png")}
	logs := &serviceLog{}
	s := NewPotatoService(Dependencies{Runner: r, Notifier: n, EmitLog: logs.add})
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	hostEventSettled(t, r, s, waitingGuests("aaaa111111"))
	hostEventSettled(t, r, s, waitingGuests("aaaa111111", "bbbb222222"))
	if got := len(n.all()); got != 2 {
		t.Fatalf("%d notifications tried, want 2", got)
	}
	var failures int
	logs.mu.Lock()
	for _, e := range logs.entries {
		if strings.Contains(e.Message, "notification") {
			failures++
		}
		if strings.Contains(e.Message, "someone") || strings.Contains(e.Message, "toast failed") {
			t.Errorf("the log has the error: %q", e.Message)
		}
	}
	logs.mu.Unlock()
	if failures != 1 {
		t.Fatalf("%d failures logged, want 1", failures)
	}
	if got := s.State().PendingFriends; len(got) != 2 {
		t.Fatalf("pending: %v", got)
	}
}
