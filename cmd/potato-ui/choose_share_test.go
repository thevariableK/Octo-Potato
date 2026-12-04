package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// potato serves any app: with nothing chosen, Start hosting asks what to
// share instead of starting the default identity.
func TestChooseWhatToShare(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l})

	// Before the list is read, the CLI decides.
	if s.State().DefaultUnset {
		t.Fatal("unset before any listing")
	}
	s.RefreshShares()
	if got := s.State(); !got.DefaultUnset || got.Shares[0].Service != "nothing chosen yet" || got.Shares[0].TCP != "" {
		t.Fatalf("listing: %+v", got)
	}
	if err := s.StartHost(); !errors.Is(err, errChooseFirst) {
		t.Fatalf("StartHost = %v", err)
	}
	r.mu.Lock()
	starts := r.hostStarts
	r.mu.Unlock()
	if starts != 0 {
		t.Fatal("started with nothing chosen")
	}

	// A picked share, or a new one, starts as usual.
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "movies"}) {
		t.Fatalf("picked share: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// A default identity that exists isn't asked about: potato repeats
	// what it shares.
	l.mu.Lock()
	l.list.Shares = append(l.list.Shares, lists.Share{Default: true, Status: lists.StatusStopped, Friends: friends(0)})
	l.mu.Unlock()
	s.RefreshShares()
	if err := s.SelectShare(""); err != nil {
		t.Fatal(err)
	}
	if s.State().DefaultUnset {
		t.Fatal("an existing default identity is unset")
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{}) {
		t.Fatalf("default identity: %+v, %v", r.hostOpts, err)
	}
	// If potato asks anyway, the refusal offers to choose.
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "no-service", Message: "say what to share"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().HostRefusal != nil })
	if ref := s.State().HostRefusal; !ref.Choose || !strings.Contains(ref.Title, "Choose") {
		t.Fatalf("refusal: %+v", ref)
	}
}
