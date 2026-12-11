package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/settings"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestStartTestHostPreservesShareAndPopulatesPorts(t *testing.T) {
	store := &memorySettings{value: settings.Settings{Theme: settings.ThemeDitherfield, HostShare: "coop"}}
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, Settings: store})

	if err := s.StartTestHost(); err != nil {
		t.Fatalf("StartTestHost: %v", err)
	}
	r.mu.Lock()
	opts := r.hostOpts
	proc := r.hostProc
	r.mu.Unlock()
	if !opts.SelfTest {
		t.Fatalf("runner got SelfTest=false (%+v)", opts)
	}
	if st := s.State(); st.Host.Phase != PhaseStarting || !st.Host.SelfTest || st.HostShare != "coop" {
		t.Fatalf("unexpected starting state: %+v", st)
	}

	link := appLink(t, apps.SelfTest, []uint16{45000}, []uint16{45001})
	r.hostEvent(&stream.Hosting{
		Type:   stream.TypeHosting,
		Invite: link,
		Target: "127.0.0.1",
		Ports: []stream.Endpoint{
			{Proto: "tcp", Port: 45000},
			{Proto: "udp", Port: 45001},
		},
	})

	st := s.State()
	if st.Host.Phase != PhaseReady || !st.Host.SelfTest {
		t.Fatalf("host state: %+v", st.Host)
	}
	if st.Host.Invite != link || st.Host.TCP != "45000" || st.Host.UDP != "45001" || st.Host.Target != "127.0.0.1" {
		t.Fatalf("host selftest details: %+v", st.Host)
	}
	if st.HostShare != "coop" {
		t.Fatalf("HostShare changed: got %q, want %q", st.HostShare, "coop")
	}
	if store.saves != 0 {
		t.Fatalf("selftest saved settings %d times; want 0", store.saves)
	}

	// Port status checks during a selftest keep its connection-test ready message
	// instead of reverting to generic "tunnel ready".
	r.hostEvent(&stream.Port{Type: stream.TypePort, Address: "127.0.0.1:45000", Accepting: true})
	if got := s.State().Host.Message; got != "connection test ready — send the invite to a friend" {
		t.Fatalf("host message after Accepting port event: %q", got)
	}
	report := s.fieldReport(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	if !strings.Contains(report, "Hosting: ready") || !strings.Contains(report, "; app selftest\n") {
		t.Fatalf("host selftest missing in report:\n%s", report)
	}

	s.StopHost(st.Host.Run)
	proc.waitCh <- nil
	waitFor(t, "test host to become idle", func() bool {
		return s.State().Host.Phase == PhaseIdle
	})
	if st := s.State(); st.Host.SelfTest || st.HostShare != "coop" {
		t.Fatalf("after stop: host=%+v share=%q", st.Host, st.HostShare)
	}
}

func TestRunSelfTestSendsCommandAndUpdatesReport(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := appLink(t, apps.SelfTest, []uint16{45000}, []uint16{45001})
	if err := s.StartJoin(link); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	run := s.State().Join.Run

	if err := s.RunSelfTest(run); err == nil {
		t.Fatal("RunSelfTest succeeded before forwarding")
	}

	r.joinEvent(forwarding)
	st := s.State()
	if !st.Join.SelfTest || st.Join.AccessLabel != "Test page (browser)" || st.Join.Access != "http://127.0.0.1:45000/" {
		t.Fatalf("unexpected join selftest state: %+v", st.Join)
	}

	if err := s.RunSelfTest(run + 1); err == nil {
		t.Fatal("RunSelfTest succeeded with stale run ID")
	}

	r.joinEvent(&stream.Quality{
		Type:      stream.TypeQuality,
		State:     stream.StateDirect,
		LatencyMs: 18,
	})
	st = s.State()
	if st.Join.Path != stream.PathDirect || st.Join.LatencyMs != 18 {
		t.Fatalf("expected direct/18ms quality telemetry, got %+v", st.Join)
	}

	r.answerJoin(func(line string) *stream.Ack {
		if line != "test" {
			return &stream.Ack{Error: &stream.Error{Code: "unknown-command", Message: line}}
		}
		r.joinEvent(&stream.TestResult{
			Type:        stream.TypeTest,
			TCPOK:       true,
			TCPMs:       12,
			UDPSent:     20,
			UDPReceived: 20,
			UDPBigOK:    true,
			UDPAvgMs:    15,
			UDPJitterMs: 2,
			OK:          true,
			Summary:     "TCP 12 ms, UDP 20/20 pkts ok",
		})
		return &stream.Ack{Message: "TCP 12 ms, UDP 20/20 pkts ok"}
	})

	if err := s.RunSelfTest(run); err != nil {
		t.Fatalf("RunSelfTest: %v", err)
	}
	if !slices.Contains(r.joinProc.sent(), "test") {
		t.Fatalf("sent commands %v do not include test", r.joinProc.sent())
	}
	st = s.State()
	if st.TestBusy || st.TestError != "" {
		t.Fatalf("busy/error after ok: busy=%v err=%q", st.TestBusy, st.TestError)
	}
	if st.Join.TestResult != "TCP 12 ms, UDP 20/20 pkts ok" || st.Join.TestWarn {
		t.Fatalf("join test state: %+v", st.Join)
	}
	if m := st.Join.TestMetrics; m == nil || !m.TCPOK || m.TCPMs != 12 || m.UDPSent != 20 || m.UDPReceived != 20 || !m.UDPBigOK || m.UDPAvgMs != 15 || m.UDPJitterMs != 2 {
		t.Fatalf("join test metrics: %+v", m)
	}

	report := s.fieldReport(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	if !strings.Contains(report, "; app selftest\n") {
		t.Fatalf("report missing join app selftest:\n%s", report)
	}
	if !strings.Contains(report, "  test: TCP 12 ms, UDP 20/20 pkts ok\n") {
		t.Fatalf("report missing test line:\n%s", report)
	}

	// Non-OK test result sets TestWarn so UI highlights the warning.
	r.answerJoin(func(line string) *stream.Ack {
		r.joinEvent(&stream.TestResult{
			Type:    stream.TypeTest,
			Summary: "TCP ok (9 ms), UDP 0/20 pkts (no echo received)",
			OK:      false,
		})
		return &stream.Ack{Message: "TCP ok (9 ms), UDP 0/20 pkts (no echo received)"}
	})
	if err := s.RunSelfTest(run); err != nil {
		t.Fatalf("RunSelfTest warn: %v", err)
	}
	if st = s.State(); !st.Join.TestWarn || !strings.Contains(st.Join.TestResult, "0/20") {
		t.Fatalf("expected TestWarn=true, got %+v", st.Join)
	}
}

func TestRunSelfTestErrorsAndNonSelfTestInvite(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinEvent(forwarding)
	run := s.State().Join.Run
	if err := s.RunSelfTest(run); err == nil {
		t.Fatal("RunSelfTest allowed on non-selftest invite")
	}

	stopJoin(t, r, s)

	if err := s.StartJoin(appLink(t, apps.SelfTest, []uint16{45000}, []uint16{45001})); err != nil {
		t.Fatalf("StartJoin selftest: %v", err)
	}
	r.joinEvent(forwarding)
	run = s.State().Join.Run
	r.answerJoin(func(line string) *stream.Ack {
		return &stream.Ack{Error: &stream.Error{Code: "test-running", Message: "a connection test is already running"}}
	})
	r.joinEvent(&stream.TestResult{Type: stream.TypeTest, Summary: "earlier pass", OK: true})
	if err := s.RunSelfTest(run); err == nil {
		t.Fatal("expected ack error")
	}
	// The earlier pass isn't this run's result.
	if j := s.State().Join; j.TestResult != "" || j.TestMetrics != nil {
		t.Errorf("a test that failed to run still shows %+v", j)
	}
	if st := s.State(); st.TestBusy || st.TestError != "a connection test is already running" {
		t.Fatalf("unexpected error state: busy=%v err=%q", st.TestBusy, st.TestError)
	}
	// A potato.exe from before connection tests can still join one.
	r.answerJoin(func(line string) *stream.Ack {
		return &stream.Ack{Error: &stream.Error{Code: "unknown-command", Message: `unknown command "test"; type help`}}
	})
	if err := s.RunSelfTest(run); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("an older potato.exe: %v", err)
	}
	// A lost connection's result says nothing about the next one.
	r.joinEvent(&stream.TestResult{Type: stream.TypeTest, Summary: "earlier pass", OK: true})
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateLost})
	if j := s.State().Join; j.TestResult != "" {
		t.Errorf("a lost connection still shows %q", j.TestResult)
	}
}
