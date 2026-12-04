package main

import (
	"strings"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestQualitySummary(t *testing.T) {
	for _, c := range []struct {
		q    stream.Quality
		want string
		warn bool
	}{
		{stream.Quality{State: "direct", LatencyMs: 23, IntervalMs: 15000, UDP: []stream.UDPTraffic{{Port: 34197, Sent: 812, Received: 790}}},
			"direct, 23 ms · UDP 34197: 812 out, 790 in (last 15 seconds)", false},
		{stream.Quality{State: "relayed", LatencyMs: 80, IntervalMs: 15000, UDP: []stream.UDPTraffic{
			{Port: 25565, Sent: 10, Received: 4, Dropped: 3},
			{Port: 25566, DialFailures: 2},
		}}, "relayed, 80 ms · UDP 25565: 10 out, 4 in, 3 dropped · UDP 25566: 0 out, 0 in, 2 tunnel flows failed (last 15 seconds)", true},
		{stream.Quality{State: "lost", IntervalMs: 50}, "lost", false},
		{stream.Quality{State: "direct", IntervalMs: 50, UDP: []stream.UDPTraffic{{Port: 1}}}, "direct · UDP 1: 0 out, 0 in (last second)", false},
	} {
		if got, warn := qualitySummary(&c.q); got != c.want || warn != c.warn {
			t.Errorf("qualitySummary(%+v)\n got %q, %v\nwant %q, %v", c.q, got, warn, c.want, c.warn)
		}
	}
}

// A join shows its latest quality report once it forwards; the host's
// friends show how each is reached and their traffic, by the latest
// peers report, which a later guest list keeps; a report saves both
// without naming anyone.
func TestQualityEvents(t *testing.T) {
	useReportNames(t)
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	quality := &stream.Quality{Type: stream.TypeQuality, State: "direct", LatencyMs: 23, IntervalMs: 15000,
		UDP: []stream.UDPTraffic{{Port: 34197, Sent: 5, Received: 6, Dropped: 1}}}
	r.joinEvent(quality)
	if got := s.State().Join; got.Quality != "" {
		t.Fatalf("quality before forwarding: %+v", got)
	}
	r.joinEvent(forwarding)
	r.joinEvent(quality)
	if got := s.State().Join; !strings.Contains(got.Quality, "UDP 34197: 5 out, 6 in, 1 dropped") || !got.QualityWarn {
		t.Fatalf("join: %+v", got)
	}

	if err := s.StartHost(); err != nil {
		t.Fatal(err)
	}
	r.hostEvent(hostingEvent(testInvite(t)))
	guests := &stream.Guests{Type: stream.TypeGuests, Guests: []stream.Guest{
		{ID: "aaaa111111", Name: "Alice", Status: stream.GuestAllowed},
		{ID: "bbbb222222", Status: stream.GuestAllowed},
	}}
	r.hostEvent(guests)
	r.hostEvent(&stream.Peers{Type: stream.TypePeers, Peers: []stream.PeerTraffic{
		{ID: "aaaa111111", Path: stream.PathDirect, RxBytes: 1200, TxBytes: 3400},
		{ID: "cccc333333", Path: stream.PathRelayed, RxBytes: 1, TxBytes: 2},
	}})
	r.hostEvent(guests)
	friends := s.State().Friends
	if len(friends) != 2 || friends[0].Path != stream.PathDirect || friends[0].RxBytes != 1200 || friends[0].TxBytes != 3400 || friends[1].Path != "" {
		t.Fatalf("friends: %+v", friends)
	}

	report := s.fieldReport(time.Time{})
	for _, want := range []string{"friends connected: 1 (1 direct, 0 relayed)", "connection: direct, 23 ms · UDP 34197: 5 out, 6 in, 1 dropped"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}

	// A kicked friend isn't shown as connected, even before the next
	// peers report.
	r.hostEvent(&stream.Guests{Type: stream.TypeGuests, Guests: []stream.Guest{
		{ID: "aaaa111111", Name: "Alice", Status: stream.GuestBlocked},
	}})
	if got := s.State().Friends[0]; got.Path != "" || got.RxBytes != 0 {
		t.Fatalf("after a kick: %+v", got)
	}
	// A friend no longer active is left out of the next report.
	r.hostEvent(guests)
	r.hostEvent(&stream.Peers{Type: stream.TypePeers, Peers: []stream.PeerTraffic{}})
	if got := s.State().Friends[0]; got.Path != "" || got.RxBytes != 0 {
		t.Fatalf("after they left: %+v", got)
	}

	// A lost connection clears the join's report until the next one.
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateLost})
	if got := s.State().Join; got.Quality != "" || got.QualityWarn {
		t.Fatalf("after a lost connection: %+v", got)
	}
}
