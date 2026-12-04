package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// logRuns says which sessions logged message.
func logRuns(l *serviceLog, message string) []int64 {
	var runs []int64
	for _, e := range l.all() {
		if e.Message == message {
			runs = append(runs, e.Run)
		}
	}
	return runs
}

// Disconnecting session A and joining the same host again as session B:
// whatever A still has to say, and a Stop meant for A, reach only A.
func TestStaleJoinSessionLeavesTheNextAlone(t *testing.T) {
	logs := &serviceLog{}
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, EmitLog: logs.add})
	link := testInvite(t)

	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	a := s.State().Join.Run
	r.mu.Lock()
	aOut, aProc := r.joinOut, r.joinProc
	r.mu.Unlock()
	aOut.Event(forwarding)
	s.StopJoin(a)
	aProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "session A to end", func() bool { return s.State().Join.Phase == PhaseIdle })

	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	b := s.State().Join.Run
	if b == 0 || b == a {
		t.Fatalf("session tokens %d then %d", a, b)
	}
	r.joinEvent(forwarding)

	aOut.Line("late line from A")
	aOut.Event(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "connect-failed", Message: "late"}})
	s.finishJoin(a, false, errors.New("exit status 1"))
	s.StopJoin(a)
	s.StopJoin(0)
	if got := s.State(); got.Join.Phase != PhaseReady || got.Join.Run != b || got.JoinRefusal != nil {
		t.Fatalf("session B after A's leftovers: %+v, refusal %+v", got.Join, got.JoinRefusal)
	}
	r.mu.Lock()
	bOut := r.joinOut
	r.mu.Unlock()
	bOut.Line("line from B")
	if got := logRuns(logs, "late line from A"); !slices.Equal(got, []int64{a}) {
		t.Errorf("A's line logged as %v", got)
	}
	if got := logRuns(logs, "line from B"); !slices.Equal(got, []int64{b}) {
		t.Errorf("B's line logged as %v", got)
	}

	s.StopJoin(b)
	if got := s.State().Join.Phase; got != PhaseStopping {
		t.Fatalf("Stop for B: %q", got)
	}
	r.joinProc.waitCh <- nil
	waitFor(t, "session B to end", func() bool { return s.State().Join.Phase == PhaseIdle })
}

// The same for a host share restarted as session B, which has its own
// commands and pending friends: A's late answer to a command with the
// same number, its guest list, exit, Stop and approvals touch nothing.
func TestStaleHostSessionLeavesTheNextAlone(t *testing.T) {
	logs := &serviceLog{}
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, EmitLog: logs.add})

	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	a := s.State().Host.Run
	r.hostEvent(hostingEvent("potato://join/a"))
	r.hostEvent(pendingGuests("aaaa1111"))
	r.mu.Lock()
	aOut, aProc := r.hostOut, r.hostProc
	r.mu.Unlock()
	stopRun(t, r, s)

	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	b := s.State().Host.Run
	if b == 0 || b == a {
		t.Fatalf("session tokens %d then %d", a, b)
	}
	r.hostEvent(hostingEvent("potato://join/b"))
	r.hostEvent(pendingGuests("bbbb2222"))
	r.mu.Lock()
	bProc := r.hostProc
	r.mu.Unlock()
	if bProc == aProc {
		t.Fatal("one process for both sessions")
	}
	sent := make(chan error, 1)
	go func() { sent <- s.SendHostCommand(b, "list") }()
	waitFor(t, "B's command", func() bool { return len(bProc.sent()) == 1 })

	aOut.Event(&stream.Ack{Type: stream.TypeAck, ID: "1", Error: &stream.Error{Message: "stale"}})
	aOut.Event(pendingGuests("aaaa1111"))
	aOut.Line("late line from A")
	s.finishHost(a, false, errors.New("exit status 1"))
	s.StopHost(a)
	s.StopHost(0)
	if err := s.ApproveFriend(a, "aaaa1111"); err == nil {
		t.Error("an approval for session A was sent to B")
	}
	if err := s.SendHostCommand(a, "kick Alice"); err == nil {
		t.Error("a command for session A was sent to B")
	}
	if err := s.SendHostCommand(0, "kick Alice"); err == nil || !strings.Contains(err.Error(), "doesn't show") {
		t.Errorf("a command for no session: %v", err)
	}
	got := s.State()
	if got.Host.Phase != PhaseReady || got.Host.Run != b || got.HostRefusal != nil || !slices.Equal(got.PendingFriends, []string{"bbbb2222"}) {
		t.Fatalf("session B after A's leftovers: %+v, pending %v", got.Host, got.PendingFriends)
	}
	select {
	case err := <-sent:
		t.Fatalf("B's command finished on A's answer: %v", err)
	default:
	}
	if got := logRuns(logs, "late line from A"); !slices.Equal(got, []int64{a}) {
		t.Errorf("A's line logged as %v", got)
	}

	// B's own answers settle B's commands.
	r.hostEvent(&stream.Ack{Type: stream.TypeAck, ID: "1", Message: "nobody waiting"})
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if got := logRuns(logs, "nobody waiting"); !slices.Equal(got, []int64{b}) {
		t.Errorf("B's reply logged as %v", got)
	}
	r.answerHost(func(string) *stream.Ack { return &stream.Ack{} })
	if err := s.ApproveFriend(b, "bbbb2222"); err != nil {
		t.Fatal(err)
	}
	if got := bProc.sent(); !slices.Equal(got, []string{"list", "allow bbbb2222"}) {
		t.Fatalf("B was sent %q", got)
	}
	stopRun(t, r, s)
}
