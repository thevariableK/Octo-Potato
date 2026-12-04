package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestDescribeJoinRefusal(t *testing.T) {
	fika, err := planInvite(appLink(t, "fika", []uint16{6969}, []uint16{25565}))
	if err != nil || fika.Profile == nil {
		t.Fatalf("plan: %+v, %v", fika, err)
	}
	details := func(lp stream.LocalPort) json.RawMessage {
		b, _ := json.Marshal(lp)
		return b
	}
	for _, c := range []struct {
		name  string
		e     *stream.Error
		plan  joinplan.Plan
		title string
		says  []string
		retry bool
	}{
		{"busy", &stream.Error{Code: "port-busy", Message: "m", Details: details(stream.LocalPort{Proto: "tcp", Port: 6969, Bind: "127.0.0.1"})}, fika,
			"in use", []string{"TCP port 6969 on 127.0.0.1", "a " + fika.Profile.Name + " server"}, true},
		{"busy, no details", &stream.Error{Code: "port-busy", Message: "m"}, joinplan.Plan{},
			"in use", []string{"One of the invite's ports", "a server"}, true},
		{"busy, odd details", &stream.Error{Code: "port-busy", Message: "m", Details: details(stream.LocalPort{Proto: "sctp", Port: 1})}, joinplan.Plan{},
			"in use", []string{"One of the invite's ports"}, true},
		{"unavailable", &stream.Error{Code: "port-unavailable", Message: "m", Details: details(stream.LocalPort{Proto: "udp", Port: 25565, Bind: "127.0.0.1"})}, fika,
			"open a port", []string{"UDP port 25565", "protocol=udp"}, true},
		{"relay", &stream.Error{Code: "connect-failed", Message: "m"}, fika, "network", []string{"internet connection"}, true},
		{"invite", &stream.Error{Code: "invite-invalid", Message: "m"}, fika, "can't be used", []string{"send the invite again"}, false},
		{"unknown", &stream.Error{Code: "new-thing", Message: "do this"}, fika, "couldn't join", nil, false},
	} {
		r := describeJoinRefusal(c.e, c.plan)
		if r == nil || r.Code != c.e.Code || r.Message != c.e.Message || !strings.Contains(r.Title, c.title) || r.Retry != c.retry {
			t.Errorf("%s: %+v", c.name, r)
			continue
		}
		for _, s := range c.says {
			if !strings.Contains(r.Advice, s) {
				t.Errorf("%s: advice %q lacks %q", c.name, r.Advice, s)
			}
		}
	}
	if r := describeJoinRefusal(&stream.Error{Message: "no code"}, fika); r != nil {
		t.Errorf("uncoded error got a panel: %+v", r)
	}
	if r := describeJoinRefusal(nil, fika); r != nil {
		t.Errorf("no error got a panel: %+v", r)
	}
}

func joinStopped(code string) *stream.Stopped {
	return &stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: code, Message: "potato says " + code}}
}

// A refused join gets its panel, which offers to join the same invite
// again; a connection that ends after forwarding doesn't.
func TestJoinRefusalInTheService(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.RetryJoin(); err == nil {
		t.Fatal("retried with nothing refused")
	}
	link := testInvite(t)
	if err := s.StartJoin(link); err != nil {
		t.Fatal(err)
	}
	r.joinEvent(joinStopped("port-busy"))
	r.joinProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().JoinRefusal != nil })
	got := s.State()
	if got.Join.Phase != PhaseError || got.JoinRefusal.Code != "port-busy" || !got.JoinRefusal.Retry || got.Join.Message != "potato says port-busy" {
		t.Fatalf("after the refusal: %+v %+v", got.Join, got.JoinRefusal)
	}

	// Try again joins the same invite, even if the box was edited.
	if err := s.RetryJoin(); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	starts, invite := r.joinStarts, r.joinInvite
	r.mu.Unlock()
	if starts != 2 || invite != link || s.State().JoinRefusal != nil {
		t.Fatalf("retry: %d starts, %q, %+v", starts, invite, s.State().JoinRefusal)
	}

	// Once forwarding, an error ends the connection: no refusal panel.
	r.joinEvent(forwarding)
	waitFor(t, "forwarding", func() bool { return s.State().Join.Phase == PhaseReady })
	r.joinEvent(joinStopped("connect-failed"))
	r.joinProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the end", func() bool { return s.State().Join.Phase == PhaseError })
	if got := s.State(); got.JoinRefusal != nil {
		t.Fatalf("an ended connection shown as a refusal: %+v", got.JoinRefusal)
	}

	// Dismiss clears it, as does another invite.
	for name, clear := range map[string]func(){
		"dismiss":      s.DismissJoinRefusal,
		"another link": func() { s.PresentInvite(appLink(t, "jellyfin", []uint16{8096}, nil)) },
		"a bad invite": func() { s.StartJoin("potato://join/nonsense") },
	} {
		if err := s.StartJoin(link); err != nil {
			t.Fatal(err)
		}
		r.joinEvent(joinStopped("invite-invalid"))
		r.joinProc.waitCh <- errors.New("exit status 1")
		waitFor(t, "the refusal", func() bool { return s.State().JoinRefusal != nil })
		if err := s.RetryJoin(); err == nil {
			t.Errorf("%s: retried an invalid invite", name)
		}
		clear()
		if got := s.State(); got.JoinRefusal != nil {
			t.Errorf("%s: refusal kept: %+v", name, got.JoinRefusal)
		}
	}
	if got := s.State(); got.Join.Phase == PhaseStarting {
		t.Fatalf("a join is running: %+v", got.Join)
	}
}
