package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestHostArgs(t *testing.T) {
	for _, c := range []struct {
		opts HostOptions
		want string
	}{
		{HostOptions{}, "host -events json -copy=false"},
		{HostOptions{Share: "game"}, "host -events json -copy=false -share game"},
		{HostOptions{Share: "tv", App: "jellyfin"}, "host -events json -copy=false -share tv -app jellyfin"},
		{HostOptions{Share: "game", KeepGuests: "0123456789abcdef"}, "host -events json -copy=false -share game -keep-guests=0123456789abcdef"},
	} {
		if got := strings.Join(hostArgs(c.opts), " "); got != c.want {
			t.Errorf("%+v: %q, want %q", c.opts, got, c.want)
		}
	}
}

// refuse has a host run end with e, as potato's stopped event says it.
func refuse(t *testing.T, r *fakeRunner, s *PotatoService, start func() error, e *stream.Error) *HostRefusal {
	t.Helper()
	if err := start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: e})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().Host.Phase == PhaseError })
	got := s.State()
	if got.Host.Message != e.Message {
		t.Errorf("message = %q, want the CLI's %q", got.Host.Message, e.Message)
	}
	if got.HostRefusal == nil {
		t.Fatalf("no refusal for %s", e.Code)
	}
	return got.HostRefusal
}

func details(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func stopRun(t *testing.T, r *fakeRunner, s *PotatoService) {
	t.Helper()
	s.StopHost(s.State().Host.Run)
	r.hostProc.waitCh <- nil
	waitFor(t, "the run to end", func() bool { return s.State().Host.Phase == PhaseIdle })
}

func TestAudienceChangeRefusal(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	change := stream.AudienceChange{
		Recorded:  &stream.Service{App: "custom", Target: "127.0.0.1", Ports: []stream.Endpoint{{Proto: "tcp", Port: 7777}}},
		Requested: stream.Service{App: "fika", Target: "127.0.0.1", Ports: []stream.Endpoint{{Proto: "tcp", Port: 6969}, {Proto: "udp", Port: 25565}}},
		Approved:  []string{"aaaa1111"},
		Blocked:   []string{"bbbb2222"},
		Digest:    "0123456789abcdef",
	}
	ref := refuse(t, r, s, s.StartHost, &stream.Error{Code: "audience-change", Message: "asks first: -keep-guests=" + change.Digest, Details: details(t, change)})
	want := &AudienceView{
		Share:     "the default identity",
		Recorded:  "custom at 127.0.0.1 · TCP 7777",
		Requested: "fika at 127.0.0.1 · TCP 6969 · UDP 25565",
		Who:       "These approved friends keep access:",
		Friends:   []string{"aaaa1111"},
		Blocked:   1,
	}
	if !reflect.DeepEqual(ref.Audience, want) {
		t.Errorf("audience = %+v\nwant %+v", ref.Audience, want)
	}
	// Keep access and start confirms exactly that change, once.
	if err := s.KeepAccessAndStart(); err != nil {
		t.Fatalf("KeepAccessAndStart: %v", err)
	}
	if r.hostOpts != (HostOptions{KeepGuests: change.Digest}) || s.State().HostRefusal != nil {
		t.Fatalf("opts = %+v, refusal %+v", r.hostOpts, s.State().HostRefusal)
	}
	stopRun(t, r, s)
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{}) {
		t.Fatalf("the next start: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// Open mode lists nobody: anyone with the invite gets in. Without a
	// record the baseline is unknown.
	change.InviteHolders, change.Recorded = true, nil
	ref = refuse(t, r, s, s.StartHost, &stream.Error{Code: "audience-change", Message: "asks first", Details: details(t, change)})
	if ref.Audience.Who != inviteHoldersNote || len(ref.Audience.Friends) != 0 || !strings.HasPrefix(ref.Audience.Recorded, "unknown") {
		t.Errorf("open audience = %+v", ref.Audience)
	}
	// Cancel changes nothing, and leaves nothing to confirm.
	s.DismissRefusal()
	if got := s.State(); got.HostRefusal != nil || got.Host.Phase != PhaseIdle {
		t.Fatalf("after Cancel: %+v", got)
	}
	if err := s.KeepAccessAndStart(); err == nil {
		t.Fatal("confirmed a dismissed refusal")
	}

	// Details the window can't read offer nothing it can't bind to.
	ref = refuse(t, r, s, s.StartHost, &stream.Error{Code: "audience-change", Message: "asks first", Details: json.RawMessage(`{"share":""}`)})
	if ref.Audience != nil {
		t.Errorf("audience from details without a digest: %+v", ref.Audience)
	}
	if err := s.KeepAccessAndStart(); err == nil {
		t.Fatal("confirmed a change without a digest")
	}
}

func TestAdoptedIdentityRefusal(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	ref := refuse(t, r, s, s.StartHost, &stream.Error{Code: "identity-adopted", Message: "moved",
		Details: details(t, stream.IdentityAdopted{Share: "game"})})
	if ref.StartShare != "game" || !strings.Contains(ref.Advice, `"game"`) {
		t.Fatalf("refusal = %+v", ref)
	}
	// Starting it hosts that share from now on.
	if err := s.StartAdoptedShare(); err != nil {
		t.Fatalf("StartAdoptedShare: %v", err)
	}
	if r.hostOpts != (HostOptions{Share: "game"}) || s.State().HostShare != "game" {
		t.Fatalf("opts = %+v, state share %q", r.hostOpts, s.State().HostShare)
	}
	stopRun(t, r, s)
	if err := s.StartHost(); err != nil || r.hostOpts.Share != "game" {
		t.Fatalf("the next start: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// A share removed since offers nothing to start.
	s.mu.Lock()
	s.state.HostShare = ""
	s.mu.Unlock()
	ref = refuse(t, r, s, s.StartHost, &stream.Error{Code: "identity-adopted", Message: "moved",
		Details: details(t, stream.IdentityAdopted{Share: "game", Removed: true})})
	if ref.StartShare != "" || !strings.Contains(ref.Advice, "new share") {
		t.Fatalf("removed share's refusal = %+v", ref)
	}
	if err := s.StartAdoptedShare(); err == nil {
		t.Fatal("started a removed share")
	}
}

// Keep access and start confirms the change for the share that was
// refused.
func TestKeepAccessForASavedShare(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	s.mu.Lock()
	s.state.HostShare = "game"
	s.mu.Unlock()
	change := stream.AudienceChange{Share: "game", Approved: []string{}, Blocked: []string{}, Digest: "fedcba9876543210"}
	refuse(t, r, s, s.StartHost, &stream.Error{Code: "audience-change", Message: "asks first", Details: details(t, change)})
	if err := s.KeepAccessAndStart(); err != nil {
		t.Fatalf("KeepAccessAndStart: %v", err)
	}
	if r.hostOpts != (HostOptions{Share: "game", KeepGuests: change.Digest}) {
		t.Fatalf("opts = %+v", r.hostOpts)
	}
}

// A coded error after the share went online isn't a refusal to start.
func TestErrorAfterHostingIsNoRefusal(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "share-busy", Message: "lost the share"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State(); got.HostRefusal != nil || got.Host.Message != "lost the share" {
		t.Errorf("state = %+v", got)
	}
}

func TestOtherRefusals(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	for code, says := range map[string]string{
		"share-busy":     "Stop it there",
		"record-invalid": "Nothing was changed",
		"record-too-new": "Nothing was changed",
		"adopt-pending":  "Finish or undo",
		// A code this window doesn't know: the CLI's message says it all.
		"something-new": "",
	} {
		ref := refuse(t, r, s, s.StartHost, &stream.Error{Code: code, Message: "potato says " + code})
		if !strings.Contains(ref.Advice, says) || ref.Message != "potato says "+code || ref.Audience != nil || ref.StartShare != "" {
			t.Errorf("%s: %+v", code, ref)
		}
		s.DismissRefusal()
	}
	// An error without a code is no refusal: the status says it.
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Message: "broke"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State(); got.HostRefusal != nil || got.Host.Message != "broke" {
		t.Errorf("state = %+v", got)
	}
}
