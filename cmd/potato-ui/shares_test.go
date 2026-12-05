package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func friends(n int) *int { return &n }

func TestShareRows(t *testing.T) {
	jelly := stream.Service{App: "jellyfin", Target: "127.0.0.1", Ports: []stream.Endpoint{{Proto: "tcp", Port: 8096}}}
	got := shareRows(lists.Shares{Shares: []lists.Share{
		{Name: "movies", Status: lists.StatusRunning, Record: &jelly, Friends: friends(1)},
		{Name: "broken", Status: lists.StatusStopped, RecordError: "record-invalid", RecordFile: "x/share.json", Friends: nil},
		{Name: "fresh", Status: lists.StatusStopped, Friends: friends(0)},
	}})
	want := []ShareRow{
		// No default identity listed: it shares nothing until told what.
		{Label: "Default identity", Service: "nothing chosen yet", Status: "not created yet", Friends: "no friends yet"},
		{Name: "movies", Label: "movies", Service: "jellyfin at 127.0.0.1 · TCP 8096", TCP: "8096", Target: "127.0.0.1", Status: "running", Friends: "1 approved friend"},
		{Name: "broken", Label: "broken", Service: "unknown: its record can't be read", Status: "stopped", Friends: "guest list unreadable", Problem: "its record is damaged: x/share.json"},
		{Name: "fresh", Label: "fresh", Service: "nothing recorded yet", Status: "stopped", Friends: "0 approved friends"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows:\n got %+v\nwant %+v", got, want)
	}

	// A listed default identity is that row, first, with its record or,
	// without one, what plain `potato host` shares.
	got = shareRows(lists.Shares{Shares: []lists.Share{{Default: true, Status: lists.StatusStopped, Friends: friends(2)}}})
	if len(got) != 1 || got[0].Name != "" || got[0].Friends != "2 approved friends" || got[0].TCP != "6969" {
		t.Errorf("default row: %+v", got)
	}
	if note := sharesNote(&lists.Adoption{Name: "game", Error: "adopt-pending"}); !strings.Contains(note, `share "game"`) || !strings.Contains(note, "Finish the move") {
		t.Errorf("adoption note: %q", note)
	}
	if note := sharesNote(&lists.Adoption{Error: "adopt-conflict"}); !strings.Contains(note, "damaged") {
		t.Errorf("damaged adoption note: %q", note)
	}

	// After `share adopt`, the default identity's row says where it went.
	got = shareRows(lists.Shares{Adopted: &stream.IdentityAdopted{Share: "game"}})
	if len(got) != 1 || got[0].Status != "moved" || !strings.Contains(got[0].Problem, `"game"`) {
		t.Errorf("adopted default row: %+v", got)
	}
}

type fakeLister struct {
	mu    sync.Mutex
	list  lists.Shares
	err   error
	calls int
	// changeErr fails RemoveShare and AdoptShare; hold, when set, keeps
	// RemoveShare running until it is closed.
	changeErr error
	hold      chan struct{}
	// entered and pause, when set, hold the next listing (pauseNext).
	entered, pause chan struct{}
}

func (l *fakeLister) Shares(context.Context) (lists.Shares, error) {
	l.mu.Lock()
	l.calls++
	list, err, entered, pause := l.list, l.err, l.entered, l.pause
	l.entered, l.pause = nil, nil
	l.mu.Unlock()
	if pause != nil {
		// The listing is taken: what changes now isn't in it.
		close(entered)
		<-pause
	}
	return list, err
}

// pauseNext makes the next listing wait, once it has read the list, until
// release is closed; entered is closed when it does.
func (l *fakeLister) pauseNext() (entered, release chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entered, l.pause = make(chan struct{}), make(chan struct{})
	return l.entered, l.pause
}

func (l *fakeLister) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

func TestSharesInTheService(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	var logs serviceLog
	s := NewPotatoService(Dependencies{Runner: r, Shares: l, EmitLog: logs.add})
	if len(s.State().Apps) == 0 || len(s.State().Shares) != 0 {
		t.Fatalf("before listing: %+v", s.State())
	}
	if err := s.RefreshShares(); err != nil {
		t.Fatal(err)
	}
	if got := s.State().Shares; len(got) != 2 || got[1].Name != "movies" {
		t.Fatalf("shares = %+v", got)
	}

	// A failure shows in the panel, not the log: it may name files.
	l.mu.Lock()
	l.err = errors.New("couldn't list the saved shares: secret/path")
	l.mu.Unlock()
	if err := s.RefreshShares(); err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.SharesError == "" || len(got.Shares) != 2 || len(logs.all()) != 0 {
		t.Fatalf("after a failed listing: %+v, log %v", got, logs.all())
	}
	if err := s.CreateShare("unlisted", "jellyfin"); err == nil || r.hostStarts != 0 {
		t.Fatalf("creation with stale listing: starts=%d, err=%v", r.hostStarts, err)
	}
	l.mu.Lock()
	l.err = nil
	l.mu.Unlock()

	// Picking a share makes Start hosting start it.
	if err := s.SelectShare("nope"); err == nil {
		t.Fatal("picked a share that isn't listed")
	}
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "movies"}) {
		t.Fatalf("start: %+v, %v", r.hostOpts, err)
	}
	if err := s.SelectShare(""); err == nil {
		t.Fatal("picked another share while hosting")
	}
	// Going online and ending list the shares again: the status changed.
	// Requests while one waits are one listing, after the run ended.
	before := l.count()
	r.hostEvent(hostingEvent(testInvite(t)))
	stopRun(t, r, s)
	waitFor(t, "another listing", func() bool { return l.count() > before })
	waitFor(t, "no listing waiting", func() bool { return !s.refreshQueued.Load() })

	// A new share names a catalog app, and becomes the one hosted.
	for _, c := range []struct{ name, app, says string }{
		{"Movies", "jellyfin", "lowercase letters"},
		{"-x", "jellyfin", "lowercase letters"},
		{"tv", "custom", "pick an app"},
		{"tv", "", "pick an app"},
		{"movies", "jellyfin", "already exists"},
	} {
		if err := s.CreateShare(c.name, c.app); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("CreateShare(%q, %q) = %v, want %q", c.name, c.app, err, c.says)
		}
	}
	if err := s.CreateShare(" tv ", "jellyfin"); err != nil {
		t.Fatal(err)
	}
	if r.hostOpts != (HostOptions{Share: "tv", App: "jellyfin", CreateOnly: true}) || s.State().HostShare != "movies" {
		t.Fatalf("pending create: %+v, selected %q", r.hostOpts, s.State().HostShare)
	}
	// Another process claimed the name after the listing. Refusal must not
	// turn the next Start hosting into a restart of that other identity.
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "share-exists", Message: "already exists"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().HostRefusal != nil })
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "movies"}) {
		t.Fatalf("restart after collision: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// Picking a share forgets it, and clears a refusal and its error.
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "share-busy", Message: "busy"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().HostRefusal != nil })
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.HostRefusal != nil || got.Host.Phase != PhaseIdle {
		t.Fatalf("after picking: %+v", got)
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "movies"}) {
		t.Fatalf("picked share: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)
}

// A create run shows the share it creates, not the selected one. If it
// ends before going online, Start hosting starts the new share once a
// listing shows potato saved it, and the old one if it didn't. A name
// taken meanwhile offers to pick another.
func TestCreateRunEndingEarly(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l})
	s.RefreshShares()
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	list := func(names ...string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.list.Shares = nil
		for _, n := range names {
			l.list.Shares = append(l.list.Shares, lists.Share{Name: n, Status: lists.StatusStopped, Friends: friends(0)})
		}
	}
	// end fails the create run as potato would, with code (none if ""),
	// and waits for the listing that follows.
	end := func(code string) {
		t.Helper()
		before := l.count()
		r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: code, Message: "failed"}})
		r.hostProc.waitCh <- errors.New("exit status 1")
		waitFor(t, "the run to end", func() bool { return s.State().Host.Phase == PhaseError })
		waitFor(t, "a listing", func() bool { return l.count() > before && !s.refreshQueued.Load() })
		// And for it to finish.
		s.refreshMu.Lock()
		s.refreshMu.Unlock()
	}

	// Saved, then failed to connect.
	if err := s.CreateShare("tv", "jellyfin"); err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.Creating != "tv" || got.HostShare != "movies" {
		t.Fatalf("creating: %q, selected %q", got.Creating, got.HostShare)
	}
	list("movies", "tv")
	end("")
	if got := s.State(); got.Creating != "" || got.HostShare != "tv" || got.HostRefusal != nil {
		t.Fatalf("after a failed create that saved the share: %+v", got)
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "tv", App: "jellyfin"}) {
		t.Fatalf("start: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// Failed before saving anything: the selection stays.
	if err := s.CreateShare("radio", "jellyfin"); err != nil {
		t.Fatal(err)
	}
	end("")
	if got := s.State(); got.HostShare != "tv" {
		t.Fatalf("after a failed create that saved nothing: selected %q", got.HostShare)
	}

	// A listing already under way when the run ends predates the share:
	// the one after it still selects the share.
	if err := s.CreateShare("news", "jellyfin"); err != nil {
		t.Fatal(err)
	}
	entered, release := l.pauseNext()
	go s.RefreshShares()
	<-entered
	list("movies", "tv", "news")
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Message: "failed"}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the run to end", func() bool { return s.State().Host.Phase == PhaseError })
	close(release)
	waitFor(t, "the saved share selected", func() bool { return s.State().HostShare == "news" })
	waitFor(t, "no listing waiting", func() bool { return !s.refreshQueued.Load() })
	s.refreshMu.Lock()
	s.refreshMu.Unlock()
	if err := s.SelectShare("tv"); err != nil {
		t.Fatal(err)
	}

	// Made elsewhere after the window listed the shares: the share is
	// someone else's, so the selection stays, and the form comes back.
	for _, code := range []string{"share-exists", "share-busy"} {
		list("movies", "tv")
		s.RefreshShares()
		if err := s.CreateShare("music", "jellyfin"); err != nil {
			t.Fatal(err)
		}
		list("movies", "tv", "music")
		end(code)
		got := s.State()
		if got.HostShare != "tv" || got.HostRefusal == nil || !got.HostRefusal.Rename || !strings.Contains(got.HostRefusal.Title, `"music" already exists`) {
			t.Fatalf("%s: selected %q, refusal %+v", code, got.HostShare, got.HostRefusal)
		}
	}
}

// Without potato to list them, there are no rows, and nothing fails.
func TestNoLister(t *testing.T) {
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}})
	if err := s.RefreshShares(); err != nil || len(s.State().Shares) != 0 {
		t.Fatalf("shares = %+v, %v", s.State().Shares, err)
	}
	s.refreshSharesLater()
	if s.refreshQueued.Load() {
		t.Fatal("queued a listing with nothing to list")
	}
}

// An audience change for a catalog app offers a separate share for it.
func TestRefusalOffersASeparateShare(t *testing.T) {
	change := stream.AudienceChange{Requested: stream.Service{App: "fika"}, Approved: []string{}, Blocked: []string{}, Digest: "0123456789abcdef"}
	b, _ := json.Marshal(change)
	ref, _ := describeRefusal(&stream.Error{Code: "audience-change", Details: b})
	if ref.SeparateApp != "fika" || !strings.Contains(ref.Advice, "Create a separate share") {
		t.Errorf("refusal = %+v", ref)
	}
	change.Requested.App = "custom" // ports by hand: the window can't give them
	b, _ = json.Marshal(change)
	if ref, _ := describeRefusal(&stream.Error{Code: "audience-change", Details: b}); ref.SeparateApp != "" {
		t.Errorf("custom refusal = %+v", ref)
	}
}

func sharesOut(t *testing.T, l lists.Shares) string {
	t.Helper()
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The runner's listing: `potato shares -json`, checked like the CLI.
func TestRunnerShares(t *testing.T) {
	t.Setenv("POTATO_UI_VERSION_OUT", versionOut(t, matching()))
	want := lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(3)}}}
	t.Setenv("POTATO_UI_SHARES_OUT", sharesOut(t, want))
	r := helperRunner()
	got, err := r.Shares(context.Background())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Shares = %+v, %v", got, err)
	}

	newer := want
	newer.Schema = lists.Schema + 1
	for _, c := range []struct{ name, out, errOut, exit, says string }{
		{"newer list", sharesOut(t, newer), "", "0", "same release"},
		{"garbage", "not json at all", "", "0", "couldn't read"},
		{"failure", "", "note: something\n12:00:00 no config folder found [no-config]\n", "1", "couldn't list the saved shares: no config folder found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("POTATO_UI_SHARES_OUT", c.out)
			t.Setenv("POTATO_UI_SHARES_ERR", c.errOut)
			t.Setenv("POTATO_UI_SHARES_EXIT", c.exit)
			_, err := r.Shares(context.Background())
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("Shares = %v, want %q", err, c.says)
			}
		})
	}

	// A change passes the name, confirmed, and reports potato's code.
	t.Setenv("POTATO_UI_SHARES_OUT", "")
	t.Setenv("POTATO_UI_SHARES_ERR", "")
	t.Setenv("POTATO_UI_SHARES_EXIT", "0")
	t.Setenv("POTATO_UI_ECHO_ARGS", "1")
	report, err := r.AdoptShare(context.Background(), "game")
	if err != nil || !strings.HasSuffix(report, "share adopt game") {
		t.Fatalf("AdoptShare = %q, %v", report, err)
	}
	t.Setenv("POTATO_UI_SHARES_ERR", "12:00:00 share \"tv\" is running; stop its potato host first [share-busy]")
	t.Setenv("POTATO_UI_SHARES_EXIT", "1")
	err = r.RemoveShare(context.Background(), "tv")
	var ce *cliError
	if !errors.As(err, &ce) || ce.Code != "share-busy" || !strings.Contains(ce.Message, "is running") || strings.Contains(ce.Message, "[") {
		t.Fatalf("RemoveShare = %v", err)
	}
}

// helperShares answers `shares -json` and `share ...` for
// TestHelperVersion; with POTATO_UI_ECHO_ARGS, it prints its arguments.
func helperShares() {
	if os.Getenv("POTATO_UI_ECHO_ARGS") != "" {
		fmt.Println(strings.Join(os.Args[slices.Index(os.Args, "--")+1:], " "))
	}
	fmt.Print(os.Getenv("POTATO_UI_SHARES_OUT"))
	fmt.Fprint(os.Stderr, os.Getenv("POTATO_UI_SHARES_ERR"))
	code := 0
	fmt.Sscan(os.Getenv("POTATO_UI_SHARES_EXIT"), &code)
	os.Exit(code)
}
