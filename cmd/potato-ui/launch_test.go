package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// fakeLaunches is potato's launch settings.
type fakeLaunches struct {
	mu     sync.Mutex
	list   lists.Launches
	sets   []string
	setErr error
}

func (f *fakeLaunches) Launches(context.Context) (lists.Launches, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.list
	l.Apps = slices.Clone(f.list.Apps)
	return l, nil
}

func (f *fakeLaunches) SetLaunch(_ context.Context, app, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, app+" "+path)
	if f.setErr != nil {
		return f.setErr
	}
	for i := range f.list.Apps {
		if f.list.Apps[i].App == app {
			f.list.Apps[i].Path = path
		}
	}
	return nil
}

func factorioLaunches(path string) *fakeLaunches {
	return &fakeLaunches{list: lists.Launches{Schema: lists.Schema, Apps: []lists.Launch{
		{App: "factorio", Name: "Factorio", Executable: "factorio.exe", Path: path},
	}}}
}

// fakePicker is the file dialog: it picks path, or, with none, is
// cancelled as the Wails dialog is. With wait set, it stays open until
// wait closes.
type fakePicker struct {
	mu    sync.Mutex
	path  string
	calls int
	wait  chan struct{}
}

func (p *fakePicker) PickProgram(title, name string) (string, error) {
	p.mu.Lock()
	p.calls++
	path, wait := p.path, p.wait
	p.mu.Unlock()
	if wait != nil {
		<-wait
	}
	if !strings.Contains(title, "Factorio") || name != "factorio.exe" {
		return "", errors.New("asked for the wrong program")
	}
	if path == "" {
		return pickResult("", errors.New(dialogCancelled))
	}
	return pickResult(path, nil)
}

func TestPickResult(t *testing.T) {
	if path, err := pickResult("", errors.New(dialogCancelled)); path != "" || err != nil {
		t.Errorf("cancelled: %q, %v", path, err)
	}
	if _, err := pickResult("", errors.New("no dialog")); err == nil {
		t.Error("a failed dialog was a cancel")
	}
	if path, err := pickResult(gamePath, nil); path != gamePath || err != nil {
		t.Errorf("picked: %q, %v", path, err)
	}
}

// answerJoin has the join process answer each command with reply's ack.
func (r *fakeRunner) answerJoin(reply func(line string) *stream.Ack) {
	r.mu.Lock()
	p := r.joinProc
	r.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = func(cmd stream.Command) {
		ack := reply(cmd.Line)
		ack.Type, ack.ID = stream.TypeAck, cmd.ID
		r.joinEvent(ack)
	}
}

const gamePath = `C:\Games\Factorio\bin\x64\factorio.exe`

func noPathLogged(t *testing.T, logs *serviceLog) {
	t.Helper()
	for _, e := range logs.all() {
		if strings.Contains(e.Message, `C:\Games`) {
			t.Errorf("the log names the program: %q", e.Message)
		}
	}
}

// Launch, the first time, asks which program runs, has potato keep it,
// and asks potato to start it; later presses don't ask again. The game
// closing ends the join.
func TestLaunchGame(t *testing.T) {
	logs := &serviceLog{}
	r := &fakeRunner{}
	store, picker := factorioLaunches(""), &fakePicker{path: gamePath}
	s := NewPotatoService(Dependencies{Runner: r, Launches: store, Picker: picker, EmitLog: logs.add})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	run := s.State().Join.Run
	if err := s.LaunchGame(run); err == nil {
		t.Fatal("launched before the ports forward")
	}
	r.joinEvent(forwarding)
	if got := s.State().Join; got.LaunchApp != "Factorio" {
		t.Fatalf("join: %+v", got)
	}

	r.answerJoin(func(line string) *stream.Ack {
		if line != "launch" {
			return &stream.Ack{Error: &stream.Error{Code: "unknown-command", Message: line}}
		}
		if slices.Contains(r.joinProc.sent(), "launch") && len(r.joinProc.sent()) > 1 {
			return &stream.Ack{Error: &stream.Error{Code: "launch-running", Message: "Factorio was started already"}}
		}
		r.joinEvent(&stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchStarted, App: "factorio"})
		return &stream.Ack{Message: "started Factorio; closing it ends this join"}
	})
	if err := s.LaunchGame(run); err != nil {
		t.Fatal(err)
	}
	if picker.calls != 1 || !slices.Equal(store.sets, []string{"factorio " + gamePath}) || !slices.Equal(r.joinProc.sent(), []string{"launch"}) {
		t.Fatalf("picker %d, sets %q, sent %q", picker.calls, store.sets, r.joinProc.sent())
	}
	if got := s.State(); got.Join.Launch != stream.LaunchStarted || got.LaunchBusy || got.LaunchError != "" {
		t.Fatalf("after launch: %+v busy %v error %q", got.Join, got.LaunchBusy, got.LaunchError)
	}

	// The program is known now: no question, and potato's answer shows.
	if err := s.LaunchGame(run); err == nil {
		t.Fatal("a second launch succeeded")
	}
	if picker.calls != 1 || !strings.Contains(s.State().LaunchError, "started already") {
		t.Fatalf("second launch: picker %d, error %q", picker.calls, s.State().LaunchError)
	}
	// A press meant for an earlier join does nothing.
	if err := s.LaunchGame(run - 1); err == nil || len(r.joinProc.sent()) != 2 {
		t.Fatalf("stale launch: %v, sent %q", err, r.joinProc.sent())
	}
	noPathLogged(t, logs)

	r.joinEvent(&stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchExited, App: "factorio"})
	r.joinEvent(&stream.Stopped{Type: stream.TypeStopped})
	r.joinProc.waitCh <- nil
	waitFor(t, "the join to end", func() bool { return s.State().Join.Phase == PhaseIdle })
	if got := s.State().Join.Message; !strings.Contains(got, "game closed") {
		t.Errorf("idle message %q", got)
	}
}

// Cancelling the file dialog changes nothing; potato's refusal to keep a
// program shows on the Join screen, which may name files, and not in the
// log.
func TestChooseProgram(t *testing.T) {
	logs := &serviceLog{}
	r := &fakeRunner{}
	store, picker := factorioLaunches(""), &fakePicker{}
	s := NewPotatoService(Dependencies{Runner: r, Launches: store, Picker: picker, EmitLog: logs.add})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	r.joinEvent(forwarding)
	run := s.State().Join.Run
	if err := s.LaunchGame(run); err != nil || len(store.sets) != 0 || len(r.joinProc.sent()) != 0 {
		t.Fatalf("cancelled: %v, sets %q, sent %q", err, store.sets, r.joinProc.sent())
	}

	picker.path = gamePath
	store.setErr = errors.New(gamePath + " isn't executable")
	err := s.ChooseProgram(run)
	if err == nil || strings.Contains(err.Error(), `C:\Games`) {
		t.Fatalf("ChooseProgram = %v", err)
	}
	if got := s.State().LaunchError; !strings.Contains(got, "isn't executable") {
		t.Fatalf("launch error %q", got)
	}
	noPathLogged(t, logs)

	// A join for an app potato can't start offers nothing.
	stopJoin(t, r, s)
	if err := s.StartJoin(appLink(t, "jellyfin", []uint16{8096}, nil)); err != nil {
		t.Fatal(err)
	}
	r.joinEvent(forwarding)
	if got := s.State(); got.Join.LaunchApp != "" || got.LaunchError != "" {
		t.Fatalf("jellyfin: %+v, error %q", got.Join, got.LaunchError)
	}
	if err := s.LaunchGame(s.State().Join.Run); err == nil {
		t.Fatal("launched Jellyfin")
	}
}

func stopJoin(t *testing.T, r *fakeRunner, s *PotatoService) {
	t.Helper()
	s.StopJoin(s.State().Join.Run)
	r.joinProc.waitCh <- nil
	waitFor(t, "the join to end", func() bool { return s.State().Join.Phase == PhaseIdle })
}

// A choice still open when its join ends changes nothing for the next
// join: it doesn't keep that join's buttons busy, show its error there, or
// send it anything.
func TestLaunchOutlivesJoin(t *testing.T) {
	r := &fakeRunner{}
	store := factorioLaunches("")
	picker := &fakePicker{path: gamePath, wait: make(chan struct{})}
	s := NewPotatoService(Dependencies{Runner: r, Launches: store, Picker: picker})
	link := appLink(t, "factorio", nil, []uint16{34197})
	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	r.joinEvent(forwarding)
	old := s.State().Join.Run
	launched := make(chan error, 1)
	go func() { launched <- s.LaunchGame(old) }()
	waitFor(t, "the dialog", func() bool { return s.State().LaunchBusy })

	stopJoin(t, r, s)
	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	if s.State().LaunchBusy {
		t.Fatal("the new join is busy with the old one's launch")
	}
	close(picker.wait)
	if err := <-launched; err == nil {
		t.Fatal("the old join's launch succeeded")
	}
	if got := s.State(); got.LaunchBusy || got.LaunchError != "" {
		t.Fatalf("new join: busy %v, error %q", got.LaunchBusy, got.LaunchError)
	}
	if sent := r.joinProc.sent(); len(sent) != 0 {
		t.Fatalf("sent %q", sent)
	}
}

// A game that can't start ends the join; Try again joins again without
// starting it, so a program that can't start isn't tried in a loop.
func TestLaunchFailedRetries(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, Launches: factorioLaunches(gamePath), Picker: &fakePicker{}})
	link := appLink(t, "factorio", nil, []uint16{34197})
	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	r.joinEvent(forwarding)
	failure := &stream.Error{Code: codeLaunchFailed, Message: "couldn't start Factorio: not a valid program"}
	r.answerJoin(func(string) *stream.Ack {
		r.joinEvent(&stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchFailed, App: "factorio", Message: failure.Message})
		return &stream.Ack{Error: failure}
	})
	if err := s.LaunchGame(s.State().Join.Run); err == nil {
		t.Fatal("a failed launch succeeded")
	}
	r.joinEvent(&stream.Stopped{Type: stream.TypeStopped, Error: failure})
	r.joinProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().JoinRefusal != nil })
	ref := s.State().JoinRefusal
	if !ref.Retry || !strings.Contains(ref.Title, "Factorio") || !strings.Contains(ref.Advice, "Change program") {
		t.Fatalf("refusal: %+v", ref)
	}
	if err := s.RetryJoin(); err != nil {
		t.Fatal(err)
	}
	if r.joinStarts != 2 || len(r.joinProc.sent()) != 0 {
		t.Fatalf("retry: %d starts, sent %q", r.joinStarts, r.joinProc.sent())
	}
	r.joinEvent(forwarding)
	if got := s.State().Join; got.LaunchApp != "Factorio" || got.Launch != "" {
		t.Fatalf("retried join: %+v", got)
	}
}
