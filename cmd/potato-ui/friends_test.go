package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// The friends view lists the running share's friends from each guest
// list, without pending requests; Kick and Rename send potato's own
// commands, and a rename can't let in someone who isn't allowed.
func TestFriendsView(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	run := s.State().Host.Run
	r.hostEvent(&stream.Guests{Type: stream.TypeGuests, Guests: []stream.Guest{
		{ID: "aaaa111111", Name: "Alice", Status: stream.GuestAllowed},
		{ID: "bbbb222222", Status: stream.GuestBlocked},
		{ID: "cccc333333", Status: stream.GuestOpen},
		{ID: "dddd444444", Status: stream.GuestPending},
	}})
	got := s.State()
	want := []FriendRow{
		{ID: "aaaa111111", Name: "Alice", Status: stream.GuestAllowed},
		{ID: "bbbb222222", Status: stream.GuestBlocked},
		{ID: "cccc333333", Status: stream.GuestOpen},
	}
	if !slices.Equal(got.Friends, want) || !slices.Equal(got.PendingFriends, []string{"dddd444444"}) {
		t.Fatalf("friends %+v, pending %v", got.Friends, got.PendingFriends)
	}
	// The state's list is a copy.
	got.Friends[0].Name = "changed"
	if s.State().Friends[0].Name != "Alice" {
		t.Fatal("State shares its friends")
	}

	r.answerHost(func(line string) *stream.Ack { return &stream.Ack{Message: "ok"} })
	if err := s.KickFriend(run, "aaaa111111"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameFriend(run, "aaaa111111", "  Alice \t Smith "); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ id, name string }{
		"blocked":   {"bbbb222222", "Bob"},
		"open":      {"cccc333333", "Carol"},
		"unknown":   {"eeee555555", "Eve"},
		"empty":     {"aaaa111111", " \t "},
		"too long":  {"aaaa111111", strings.Repeat("é", maxFriendName+1)},
		"control":   {"aaaa111111", "Al\x00ice"},
		"bad ID":    {"aaaa 1111", "Alice"},
		"hex name":  {"aaaa111111", "Ada"},
		"stale run": {"aaaa111111", "Alice"},
	} {
		at := run
		if name == "stale run" {
			at = run - 1
		}
		if err := s.RenameFriend(at, c.id, c.name); err == nil {
			t.Errorf("%s: renamed", name)
		}
	}
	if err := s.RenameFriend(run, "aaaa111111", strings.Repeat("é", maxFriendName)); err != nil {
		t.Errorf("a name of %d characters: %v", maxFriendName, err)
	}
	// Allow lets a blocked friend back in, and keeps an -open guest.
	for _, id := range []string{"bbbb222222", "cccc333333"} {
		if err := s.ApproveFriend(run, id); err != nil {
			t.Fatal(err)
		}
	}
	// An ID is hex: whitespace of any kind can't add a name to a command.
	for _, id := range []string{"bbbb222222 Mallory", "bbbb222222\vMallory", "Mallory", ""} {
		if err := s.ApproveFriend(run, id); err == nil {
			t.Errorf("approved %q", id)
		}
		if err := s.KickFriend(run, id); err == nil {
			t.Errorf("kicked %q", id)
		}
	}
	wantSent := []string{
		"kick aaaa111111",
		"name aaaa111111 Alice Smith",
		"name aaaa111111 " + strings.Repeat("é", maxFriendName),
		"allow bbbb222222",
		"allow cccc333333",
	}
	if sent := r.hostProc.sent(); !slices.Equal(sent, wantSent) {
		t.Fatalf("sent %q, want %q", sent, wantSent)
	}

	// The list belongs to the run: it's gone once hosting stops, and the
	// next run starts without it.
	s.StopHost(run)
	r.hostProc.waitCh <- nil
	waitFor(t, "hosting to stop", func() bool { return s.State().Host.Phase == PhaseIdle })
	if got := s.State().Friends; len(got) != 0 {
		t.Fatalf("after stopping: %+v", got)
	}
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	if got := s.State().Friends; len(got) != 0 {
		t.Fatalf("a new run: %+v", got)
	}
}
