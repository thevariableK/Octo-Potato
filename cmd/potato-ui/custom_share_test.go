package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestCustomHostArgs(t *testing.T) {
	for _, c := range []struct {
		opts HostOptions
		want string
	}{
		{HostOptions{Share: "srv", App: "custom", TCP: "7777,7778"}, "host -events json -copy=false -share srv -app custom -tcp=7777,7778 -udp="},
		{HostOptions{Share: "srv", App: "custom", UDP: "9000", Target: "192.168.1.20"}, "host -events json -copy=false -share srv -app custom -tcp= -udp=9000 -target=192.168.1.20"},
		// A catalog app's ports come from its profile.
		{HostOptions{Share: "tv", App: "jellyfin"}, "host -events json -copy=false -share tv -app jellyfin"},
		{HostOptions{Share: "srv", App: "custom", TCP: "7777", Target: "::1", KeepGuests: "0123456789abcdef"},
			"host -events json -copy=false -share srv -app custom -tcp=7777 -udp= -target=::1 -keep-guests=0123456789abcdef"},
	} {
		if got := strings.Join(hostArgs(c.opts), " "); got != c.want {
			t.Errorf("hostArgs(%+v) = %q, want %q", c.opts, got, c.want)
		}
	}
}

// A custom share is checked before anything starts, and keeps its ports
// until potato records it, as a catalog app's share keeps its app.
func TestCreateCustomShare(t *testing.T) {
	r := &fakeRunner{}
	l := &fakeLister{list: lists.Shares{Schema: lists.Schema, Shares: []lists.Share{{Name: "movies", Status: lists.StatusStopped, Friends: friends(0)}}}}
	s := NewPotatoService(Dependencies{Runner: r, Shares: l})
	s.RefreshShares()

	for _, c := range []struct{ name, tcp, udp, target, says string }{
		{"Srv", "7777", "", "", "lowercase letters"},
		{"srv", "", " ", "", "at least one"},
		{"srv", "7777x", "", "", "TCP ports are numbers"},
		{"srv", "", "0", "", "UDP ports are numbers"},
		{"srv", "", "70000", "", "UDP ports are numbers"},
		{"srv", "7777", "", "server.local", "IP address"},
		{"srv", "7777", "", "0.0.0.0", "IP address"},
		{"srv", "7777", "", "224.0.0.1", "IP address"},
		{"srv", "7777", "", "fe80::1%eth0", "IP address"},
		{"srv", "7777", "", "::", "IP address"},
		{"movies", "7777", "", "", "already exists"},
	} {
		if err := s.CreateCustomShare(c.name, c.tcp, c.udp, c.target); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("CreateCustomShare(%q, %q, %q, %q) = %v, want %q", c.name, c.tcp, c.udp, c.target, err, c.says)
		}
	}
	r.mu.Lock()
	starts := r.hostStarts
	r.mu.Unlock()
	if starts != 0 {
		t.Fatalf("%d starts for refused shares", starts)
	}

	if err := s.CreateCustomShare(" srv ", " 7777 , 7778,7777", "", " 192.168.1.20 "); err != nil {
		t.Fatal(err)
	}
	want := HostOptions{Share: "srv", App: "custom", TCP: "7777,7778", Target: "192.168.1.20"}
	if r.hostOpts != want || s.State().HostShare != "srv" {
		t.Fatalf("new share: %+v, hosting %q", r.hostOpts, s.State().HostShare)
	}
	// Refused before potato recorded it: Keep access and Start hosting
	// pass the same ports again.
	change := stream.AudienceChange{Share: "srv", Approved: []string{}, Blocked: []string{}, Digest: "0123456789abcdef"}
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "audience-change", Message: "asks", Details: details(t, change)}})
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "the refusal", func() bool { return s.State().HostRefusal != nil })
	keep := want
	keep.KeepGuests = change.Digest
	if err := s.KeepAccessAndStart(); err != nil || r.hostOpts != keep {
		t.Fatalf("keep access: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)
	if err := s.StartHost(); err != nil || r.hostOpts != want {
		t.Fatalf("restart: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// Listed from its key alone, before its record is written, it still
	// gets its ports.
	l.mu.Lock()
	l.list.Shares = append(l.list.Shares, lists.Share{Name: "srv", Status: lists.StatusStopped, Friends: friends(0)})
	l.mu.Unlock()
	s.RefreshShares()
	if err := s.StartHost(); err != nil || r.hostOpts != want {
		t.Fatalf("listed, unrecorded: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)

	// Once recorded, Start hosting passes only its name, without picking
	// it again: its record, perhaps changed in a terminal since, says
	// what it serves.
	l.mu.Lock()
	l.list.Shares[1].Record = &stream.Service{App: "custom", Target: "192.168.1.20", Ports: []stream.Endpoint{{Proto: "tcp", Port: 7777}, {Proto: "udp", Port: 9000}}}
	l.mu.Unlock()
	s.RefreshShares()
	if err := s.StartHost(); err != nil || r.hostOpts != (HostOptions{Share: "srv"}) {
		t.Fatalf("recorded share: %+v, %v", r.hostOpts, err)
	}
	stopRun(t, r, s)
}

// An address is recorded as potato should dial it.
func TestCustomShareTarget(t *testing.T) {
	for typed, want := range map[string]string{
		"":                    "",
		" ::1 ":               "::1",
		"::ffff:192.168.1.20": "192.168.1.20",
		"10.0.0.5":            "10.0.0.5",
	} {
		r := &fakeRunner{}
		s := NewPotatoService(Dependencies{Runner: r})
		if err := s.CreateCustomShare("srv", "7777", "", typed); err != nil {
			t.Fatalf("%q: %v", typed, err)
		}
		if r.hostOpts.Target != want {
			t.Errorf("%q: target %q, want %q", typed, r.hostOpts.Target, want)
		}
		stopRun(t, r, s)
	}
}
