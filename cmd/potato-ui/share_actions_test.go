package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/settings"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// RemoveShare and AdoptShare make fakeLister a ShareStore: a removal
// drops the share from the list, a move adds it.
func (l *fakeLister) RemoveShare(_ context.Context, name string) error {
	l.mu.Lock()
	hold := l.hold
	l.mu.Unlock()
	if hold != nil {
		<-hold
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changeErr != nil {
		return l.changeErr
	}
	l.list.Shares = slices.DeleteFunc(l.list.Shares, func(sh lists.Share) bool { return sh.Name == name })
	return nil
}

func (l *fakeLister) AdoptShare(_ context.Context, name string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changeErr != nil {
		return "", l.changeErr
	}
	l.list.Shares = append(l.list.Shares, lists.Share{Name: name, Status: lists.StatusStopped, Friends: friends(2)})
	l.list.Adopted, l.list.Adoption = &stream.IdentityAdopted{Share: name}, nil
	return "Moved the default host identity into share \"" + name + "\".", nil
}

// memSettings is a settings store in memory.
type memSettings struct {
	mu    sync.Mutex
	saved settings.Settings
	saves int
}

func (m *memSettings) Load() (settings.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saved, nil
}

func (m *memSettings) Save(s settings.Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved, m.saves = s, m.saves+1
	return nil
}

func (m *memSettings) share() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saved.HostShare
}

func TestRemoveShare(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	var logs serviceLog
	set := &memSettings{saved: settings.Settings{Theme: settings.ThemeDark}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l, Settings: set, EmitLog: logs.add})
	s.RefreshShares()
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	if set.share() != "movies" {
		t.Fatalf("picked share not remembered: %+v", set.saved)
	}

	for _, c := range []struct{ name, confirm, says string }{
		{"", "", "pick a saved share"},
		{"tv", "tv", "pick a saved share"},
		{"movies", "movie", "type the share's name"},
	} {
		if err := s.RemoveShare(c.name, c.confirm); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("RemoveShare(%q, %q) = %v, want %q", c.name, c.confirm, err, c.says)
		}
	}
	// Not while it is hosted.
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveShare("movies", "movies"); err == nil || !strings.Contains(err.Error(), "stop hosting") {
		t.Fatalf("removed a running share: %v", err)
	}
	stopRun(t, r, s)

	// potato's refusal shows in the panel; the error that reaches the log
	// doesn't quote it, since it may name files.
	l.mu.Lock()
	l.changeErr = &cliError{What: `remove share "movies"`, Code: "share-busy", Message: "share in secret/folder is running"}
	l.mu.Unlock()
	err := s.RemoveShare("movies", "movies")
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(s.State().SharesError, "secret/folder") {
		t.Fatalf("refused removal: %v; panel %q", err, s.State().SharesError)
	}
	l.mu.Lock()
	l.changeErr = nil
	l.mu.Unlock()

	if err := s.RemoveShare("movies", "movies"); err != nil {
		t.Fatal(err)
	}
	got := s.State()
	if got.HostShare != "" || len(got.Shares) != 1 || got.SharesError != "" || !strings.Contains(got.SharesMessage, "Removed share") {
		t.Fatalf("after removal: %+v", got)
	}
	if set.share() != "" || set.saved.Theme != settings.ThemeDark {
		t.Fatalf("settings after removal: %+v", set.saved)
	}
	for _, e := range logs.all() {
		if strings.Contains(e.Message, "secret") {
			t.Errorf("logged %q", e.Message)
		}
	}
}

func TestAdoptShare(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Default: true, Status: lists.StatusStopped, Friends: friends(2)}}}}
	set := &memSettings{saved: settings.Settings{Theme: settings.ThemeDark}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l, Settings: set})
	s.RefreshShares()

	if err := s.AdoptShare("Game"); err == nil {
		t.Fatal("moved into a share with a bad name")
	}
	// Not while the default identity is hosted.
	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	if err := s.AdoptShare("game"); err == nil || !strings.Contains(err.Error(), "stop hosting") {
		t.Fatalf("moved a running identity: %v", err)
	}
	stopRun(t, r, s)

	if err := s.AdoptShare("game"); err != nil {
		t.Fatal(err)
	}
	got := s.State()
	if got.HostShare != "game" || !strings.Contains(got.SharesMessage, "Moved") || got.Shares[0].Status != "moved" {
		t.Fatalf("after the move: %+v", got)
	}
	if set.share() != "game" {
		t.Fatalf("settings after the move: %+v", set.saved)
	}
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "game"}) {
		t.Fatalf("start after the move: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)
}

// While a share is removed, nothing starts and no other change runs: a
// start could otherwise make the share again, or run it as it goes.
func TestShareChangeBlocksStart(t *testing.T) {
	r := &fakeRunner{}
	hold := make(chan struct{})
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}, hold: hold}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l})
	s.RefreshShares()
	if err := s.SelectShare("movies"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.RemoveShare("movies", "movies") }()
	waitFor(t, "the removal running", func() bool { return s.State().SharesBusy })
	if err := s.StartHost(); err == nil || !strings.Contains(err.Error(), "wait for the share change") {
		t.Fatalf("started during a removal: %v", err)
	}
	if err := s.AdoptShare("game"); err == nil || !strings.Contains(err.Error(), "another share change") {
		t.Fatalf("two changes at once: %v", err)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.SharesBusy || got.HostShare != "" || got.Host.Phase != PhaseIdle {
		t.Fatalf("after the removal: %+v", got)
	}
}

// The default identity is offered a move only when potato would make it.
func TestCanMove(t *testing.T) {
	record := &stream.Service{App: "fika", Target: "127.0.0.1"}
	for _, c := range []struct {
		name string
		l    lists.Shares
		want bool
	}{
		{"recorded", lists.Shares{Shares: []lists.Share{{Default: true, Record: record}}}, true},
		{"no record", lists.Shares{Shares: []lists.Share{{Default: true}}}, false},
		{"bad record", lists.Shares{Shares: []lists.Share{{Default: true, RecordError: "record-invalid"}}}, false},
		{"move pending", lists.Shares{Shares: []lists.Share{{Default: true, Record: record}}, Adoption: &lists.Adoption{Name: "game"}}, false},
		{"saved share", lists.Shares{Shares: []lists.Share{{Default: true, Record: record}, {Name: "tv", Record: record}}}, true},
	} {
		rows := shareRows(c.l)
		if rows[0].CanMove != c.want {
			t.Errorf("%s: CanMove = %v", c.name, rows[0].CanMove)
		}
		for _, row := range rows[1:] {
			if row.CanMove {
				t.Errorf("%s: saved share %q offered a move", c.name, row.Name)
			}
		}
	}
}

func TestAdoptReport(t *testing.T) {
	out := "Undid an unfinished move into share \"game\" (nothing had been published); moving again.\r\n" +
		"Moved the default host identity into share \"game\": its invite and 2 approved friends carry over.\r\n" +
		"Start it with `potato host -share game`.\r\n" +
		"Plain `potato host` now asks for -new before making a fresh default identity.\r\n"
	if got := adoptReport(out); !strings.HasPrefix(got, "Undid ") || !strings.Contains(got, " Moved the default") || strings.Contains(got, "Start it") || strings.Contains(got, "\r") {
		t.Errorf("adoptReport = %q", got)
	}
	if got := adoptReport("something else\nmore\n"); got != "something else" {
		t.Errorf("adoptReport fallback = %q", got)
	}
}

// Theme and share saves running together leave both in the file.
func TestSettingsSavesTogether(t *testing.T) {
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{
		{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)},
		{Name: "tv", Status: lists.StatusStopped, Friends: friends(0)},
	}}}
	set := &memSettings{saved: settings.Settings{Theme: settings.ThemeDark}}
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, Shares: l, Settings: set})
	s.RefreshShares()
	var wg sync.WaitGroup
	themes := []string{settings.ThemeEmber, settings.ThemeRetro95}
	shares := []string{"movies", "tv", ""}
	for i := range 40 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := s.SetTheme(themes[i%len(themes)]); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := s.SelectShare(shares[i%len(shares)]); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// One last pick saves whatever the file lacks.
	s.SelectShare(s.State().HostShare)
	got := s.State()
	set.mu.Lock()
	saved := set.saved
	set.mu.Unlock()
	if saved.Theme != got.Theme || saved.HostShare != got.HostShare {
		t.Fatalf("saved %+v, window has theme %q and share %q", saved, got.Theme, got.HostShare)
	}
}

// An interrupted move is finished from the panel.
func TestResumeAdoption(t *testing.T) {
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Adoption: &lists.Adoption{Name: "game", Error: "adopt-pending"}}}
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, Shares: l})
	if err := s.ResumeAdoption(); err == nil {
		t.Fatal("resumed before the list said what to resume")
	}
	s.RefreshShares()
	if !s.State().AdoptionPending {
		t.Fatal("the panel doesn't offer to finish the move")
	}
	if err := s.ResumeAdoption(); err != nil {
		t.Fatal(err)
	}
	if got := s.State(); got.AdoptionPending || got.HostShare != "game" {
		t.Fatalf("after finishing: %+v", got)
	}
}

// The share hosted last is the one Start hosting starts next time, unless
// it is gone.
func TestRememberedShare(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	set := &memSettings{saved: settings.Settings{Theme: settings.ThemeDark, HostShare: "movies"}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l, Settings: set})
	if s.State().HostShare != "movies" {
		t.Fatalf("not loaded: %+v", s.State())
	}
	if err := s.StartHost(); err != nil || r.hostOpts.Share != "movies" {
		t.Fatalf("start: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// A new share that went online is remembered.
	s.RefreshShares()
	if err := s.CreateShare("tv", "jellyfin"); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	waitFor(t, "the new share remembered", func() bool { return set.share() == "tv" })
	stopRun(t, r, s)

	// A listing that fails forgets nothing.
	l.mu.Lock()
	l.err = errors.New("no config folder found")
	l.mu.Unlock()
	s3 := NewPotatoService(Dependencies{Runner: r, Shares: l, Settings: set})
	s3.RefreshShares()
	if s3.State().HostShare != "tv" || set.share() != "tv" {
		t.Fatalf("a failed listing forgot the share: %+v", s3.State())
	}
	l.mu.Lock()
	l.err = nil
	l.mu.Unlock()

	// One removed elsewhere is forgotten at the next listing.
	s2 := NewPotatoService(Dependencies{Runner: r, Shares: l, Settings: set})
	s2.RefreshShares()
	if got := s2.State(); got.HostShare != "" || !strings.Contains(got.SharesMessage, `"tv" is gone`) {
		t.Fatalf("gone share: %+v", got)
	}
	if set.share() != "" {
		t.Fatalf("gone share still saved: %+v", set.saved)
	}
}

func TestPotatoError(t *testing.T) {
	for in, want := range map[string][2]string{
		"12:34:56 share \"x\" is running; stop its potato host first [share-busy]\n": {"share-busy", `share "x" is running; stop its potato host first`},
		"note\n12:00:00 no config folder found\n":                                    {"", "no config folder found"},
		"": {"", ""},
		"12:00:00 the [old] share is odd [record-invalid]\r\n": {"record-invalid", "the [old] share is odd"},
		"12:00:00 stopped [by] hand\r\n":                       {"", "stopped [by] hand"},
	} {
		code, msg := potatoError([]byte(in))
		if code != want[0] || msg != want[1] {
			t.Errorf("%q: %q, %q", in, code, msg)
		}
	}
	err := &cliError{What: "do it", Code: "c", Message: "m"}
	var ce *cliError
	if !errors.As(error(err), &ce) || err.Error() != "couldn't do it: m" {
		t.Errorf("cliError: %v", err)
	}
}

func TestRemoveShareClearsStaleRefusal(t *testing.T) {
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "game", Status: lists.StatusStopped}}}}
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l})
	s.RefreshShares()
	if err := s.SelectShare("game"); err != nil {
		t.Fatal(err)
	}
	// Populate a pending audience-change refusal on "game".
	s.mu.Lock()
	s.state.HostRefusal = &HostRefusal{Code: "audience-change", Title: "Audience change"}
	s.keepDigest, s.keepShare = "deadbeef", "game"
	s.state.Host = TunnelState{Phase: PhaseError, Message: "refused"}
	s.mu.Unlock()

	if err := s.RemoveShare("game", "game"); err != nil {
		t.Fatal(err)
	}
	got := s.State()
	if got.HostRefusal != nil || got.Host.Phase != PhaseIdle {
		t.Fatalf("stale refusal survived RemoveShare: refusal=%+v host=%+v", got.HostRefusal, got.Host)
	}
	if err := s.KeepAccessAndStart(); err == nil {
		t.Fatal("KeepAccessAndStart succeeded after share removal")
	}
}
