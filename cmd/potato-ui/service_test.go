package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/protocol"
	"github.com/thevariableK/Octo-Potato/internal/settings"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

type fakeProcess struct {
	waitCh   chan error
	mu       sync.Mutex
	commands []string
	// block, when set, holds every Send until it is closed; blocked counts
	// the Sends it holds.
	block   chan struct{}
	blocked atomic.Int32
	// answer, when set, runs for every command sent, as potato would
	// answer it.
	answer func(stream.Command)
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{waitCh: make(chan error, 1)}
}

func (p *fakeProcess) Wait() error { return <-p.waitCh }

func (p *fakeProcess) Send(cmd stream.Command) error {
	if p.block != nil {
		p.blocked.Add(1)
		<-p.block
	}
	p.mu.Lock()
	p.commands = append(p.commands, cmd.Line)
	answer := p.answer
	p.mu.Unlock()
	if answer != nil {
		answer(cmd)
	}
	return nil
}

// answerHost has the host process answer each command with the ack reply
// returns for its line.
func (r *fakeRunner) answerHost(reply func(line string) *stream.Ack) {
	r.mu.Lock()
	p := r.hostProc
	r.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = func(cmd stream.Command) {
		ack := reply(cmd.Line)
		ack.Type, ack.ID = stream.TypeAck, cmd.ID
		r.hostEvent(ack)
	}
}

func (p *fakeProcess) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.commands...)
}

type fakeRunner struct {
	mu           sync.Mutex
	hostProc     *fakeProcess
	joinProc     *fakeProcess
	hostOut      Output
	hostOpts     HostOptions
	joinOut      Output
	joinInvite   string
	hostStarts   int
	joinStarts   int
	startHostErr error
	startJoinErr error
}

func (r *fakeRunner) StartHost(ctx context.Context, opts HostOptions, out Output) (HostProcess, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostStarts++
	r.hostOpts = opts
	if r.startHostErr != nil {
		return nil, r.startHostErr
	}
	r.hostProc = newFakeProcess()
	r.hostOut = out
	return r.hostProc, nil
}

func (r *fakeRunner) StartJoin(ctx context.Context, inviteText string, out Output) (Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.joinStarts++
	r.joinInvite = inviteText
	if r.startJoinErr != nil {
		return nil, r.startJoinErr
	}
	r.joinProc = newFakeProcess()
	r.joinOut = out
	return r.joinProc, nil
}

func (r *fakeRunner) emitHost(line string) {
	r.mu.Lock()
	out := r.hostOut
	r.mu.Unlock()
	out.Line(line)
}

func (r *fakeRunner) hostEvent(ev any) {
	r.mu.Lock()
	out := r.hostOut
	r.mu.Unlock()
	out.Event(ev)
}

func (r *fakeRunner) joinEvent(ev any) {
	r.mu.Lock()
	out := r.joinOut
	r.mu.Unlock()
	out.Event(ev)
}

func hostingEvent(link string) *stream.Hosting {
	return &stream.Hosting{Type: stream.TypeHosting, Invite: link}
}

// pendingGuests is a guest list with ids pending and one friend allowed.
func pendingGuests(ids ...string) *stream.Guests {
	g := &stream.Guests{Type: stream.TypeGuests, Guests: []stream.Guest{{ID: "cccc3333", Name: "Alice", Status: stream.GuestAllowed}}}
	for _, id := range ids {
		g.Guests = append(g.Guests, stream.Guest{ID: id, Status: stream.GuestPending})
	}
	return g
}

var forwarding = &stream.Forwarding{Type: stream.TypeForwarding}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func testInvite(t *testing.T) string {
	t.Helper()
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	return invite.Format(ci.Addr(), "", []uint16{6969}, []uint16{25565}, 6969)
}

// serviceLog records what the service logs.
type serviceLog struct {
	mu      sync.Mutex
	entries []LogEntry
}

func (l *serviceLog) add(e LogEntry) {
	l.mu.Lock()
	l.entries = append(l.entries, e)
	l.mu.Unlock()
}

func (l *serviceLog) has(scope, message string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.entries {
		if e.Scope == scope && e.Message == message {
			return true
		}
	}
	return false
}

func (l *serviceLog) all() []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]LogEntry(nil), l.entries...)
}

func TestHostLifecycleFollowsEvents(t *testing.T) {
	r := &fakeRunner{}
	var logs serviceLog
	s := NewPotatoService(Dependencies{Runner: r, EmitLog: logs.add})
	link := testInvite(t)
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	if got := s.State().Host.Phase; got != PhaseStarting {
		t.Fatalf("phase = %q", got)
	}
	if err := s.StartHost(); err == nil {
		t.Fatal("duplicate StartHost succeeded")
	}
	r.hostEvent(hostingEvent(link))
	if got := s.State().Host; got.Phase != PhaseReady || got.Invite != link {
		t.Fatalf("host = %+v, want ready with the invite", got)
	}

	r.hostEvent(pendingGuests("abcdef123456"))
	if got := s.State().PendingFriends; len(got) != 1 || got[0] != "abcdef123456" {
		t.Fatalf("pending friends = %v", got)
	}
	// potato answers a command with the guest list it changed, then its
	// ack: the rows are current when the button's call returns, and the
	// reply reaches the log.
	r.answerHost(func(line string) *stream.Ack {
		switch line {
		case "allow abcdef123456":
			r.hostEvent(pendingGuests())
			return &stream.Ack{Message: "allowed abcdef123456", Friend: "abcdef123456"}
		case "kick Alice":
			return &stream.Ack{Message: "blocked Alice", Warning: "not saved"}
		}
		return &stream.Ack{Error: &stream.Error{Message: "no friend \"" + strings.Fields(line)[1] + "\""}}
	})
	if err := s.ApproveFriend(s.State().Host.Run, "abcdef123456"); err != nil {
		t.Fatalf("ApproveFriend: %v", err)
	}
	if cmds := r.hostProc.sent(); len(cmds) != 1 || cmds[0] != "allow abcdef123456" {
		t.Fatalf("commands = %v", cmds)
	}
	if got := s.State().PendingFriends; len(got) != 0 {
		t.Fatalf("pending friends = %v", got)
	}
	if !logs.has("host", "allowed abcdef123456") {
		t.Errorf("the reply didn't reach the log: %v", logs.all())
	}
	// A command potato refuses fails with its reason; a warning is logged.
	if err := s.DenyFriend(s.State().Host.Run, "1111aaaa"); err == nil || err.Error() != `no friend "1111aaaa"` {
		t.Fatalf("DenyFriend = %v", err)
	}
	if err := s.SendHostCommand(s.State().Host.Run, "kick Alice"); err != nil || !logs.has("host", "warning: not saved") {
		t.Fatalf("SendHostCommand = %v; log %v", err, logs.all())
	}
	// Each guest list replaces the rows: a request answered in the
	// console, or one the CLI never announced, is shown as it stands.
	r.hostEvent(pendingGuests("2222cccc"))
	if got := s.State().PendingFriends; len(got) != 1 || got[0] != "2222cccc" {
		t.Fatalf("pending friends after a new list = %v", got)
	}

	// A port nothing answers on is named until something does.
	r.hostEvent(&stream.Port{Type: stream.TypePort, Proto: "tcp", Port: 7777, Address: "127.0.0.1:7777", Problem: "connection refused"})
	if got := s.State().Host.Message; !strings.Contains(got, "127.0.0.1:7777") || !strings.Contains(got, "connection refused") {
		t.Fatalf("message = %q", got)
	}
	r.hostEvent(&stream.Port{Type: stream.TypePort, Proto: "tcp", Port: 7777, Address: "127.0.0.1:7777", Accepting: true})
	if got := s.State().Host.Message; got != "tunnel ready" {
		t.Fatalf("message = %q", got)
	}

	s.StopHost(s.State().Host.Run)
	r.hostProc.waitCh <- errors.New("killed")
	waitFor(t, "host idle", func() bool { return s.State().Host.Phase == PhaseIdle })
}

func TestHostProcessErrorSurfaces(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.hostProc.waitCh <- errors.New("tunnel failed")
	waitFor(t, "host error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State().Host.Message; got != "tunnel failed" {
		t.Fatalf("message = %q", got)
	}

	// The CLI's last line explains an exit better than its status does.
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.emitHost("potato: host-key.json is missing; run with -restore or -new")
	r.emitHost("")
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "host error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State().Host.Message; got != "potato: host-key.json is missing; run with -restore or -new" {
		t.Fatalf("message = %q", got)
	}

	// The stopped event's error explains it best, and an exit without an
	// error after one is still a failure.
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.emitHost("some later log line")
	r.hostEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "audience-change", Message: "share x would reach approved friends with more"}})
	r.hostProc.waitCh <- nil
	waitFor(t, "host error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State().Host.Message; got != "share x would reach approved friends with more" {
		t.Fatalf("message = %q", got)
	}
}

func TestStartFailureSurfaces(t *testing.T) {
	r := &fakeRunner{startHostErr: errors.New("no such file"), startJoinErr: errors.New("no such file")}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err == nil {
		t.Fatal("StartHost succeeded")
	}
	if got := s.State().Host; got.Phase != PhaseError || !strings.Contains(got.Message, "no such file") {
		t.Fatalf("host state = %+v", got)
	}
	if err := s.StartJoin(testInvite(t)); err == nil {
		t.Fatal("StartJoin succeeded")
	}
	if got := s.State().Join; got.Phase != PhaseError || !strings.Contains(got.Message, "no such file") {
		t.Fatalf("join state = %+v", got)
	}
	// Both can be started again afterwards.
	r.mu.Lock()
	r.startHostErr, r.startJoinErr = nil, nil
	r.mu.Unlock()
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost after failure: %v", err)
	}
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin after failure: %v", err)
	}
}

func TestInviteStaysOutOfTheLog(t *testing.T) {
	var mu sync.Mutex
	var logged []string
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, EmitLog: func(e LogEntry) {
		mu.Lock()
		logged = append(logged, e.Message)
		mu.Unlock()
	}})
	link := testInvite(t)
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.hostEvent(hostingEvent(link))
	// The CLI keeps the invite off its log; a line that has it anyway is
	// still hidden.
	r.emitHost("  " + link)
	if got := s.State().Host.Invite; got != link {
		t.Fatalf("invite = %q, want %q", got, link)
	}
	r.hostProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "host error", func() bool { return s.State().Host.Phase == PhaseError })
	mu.Lock()
	defer mu.Unlock()
	for _, line := range append(logged, s.State().Host.Message) {
		if strings.Contains(line, link) {
			t.Fatalf("invite shown outside the invite panel: %q", line)
		}
	}
}

func TestShutdownWaitsForProcesses(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- s.ServiceShutdown() }()
	select {
	case err := <-done:
		t.Fatalf("ServiceShutdown returned while processes ran: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	r.hostProc.waitCh <- errors.New("killed")
	r.joinProc.waitCh <- errors.New("killed")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServiceShutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServiceShutdown didn't return after the processes ended")
	}
	// With nothing running it returns at once.
	if err := s.ServiceShutdown(); err != nil {
		t.Fatalf("idle ServiceShutdown: %v", err)
	}
}

type fakeRegistrar struct {
	registered bool
	// other is the command registered while this program isn't the holder.
	other         string
	unregisterErr error
}

func (f *fakeRegistrar) Register() error { f.registered = true; return nil }
func (f *fakeRegistrar) Holder() (string, bool, error) {
	if f.registered {
		return `"C:\Potato Tools\potato-ui.exe" "%1"`, true, nil
	}
	return f.other, false, nil
}
func (f *fakeRegistrar) Unregister() error {
	if f.unregisterErr != nil {
		return f.unregisterErr
	}
	f.registered = false
	return nil
}

func TestRegistrationStateFollowsTheRegistry(t *testing.T) {
	reg := &fakeRegistrar{}
	s := NewPotatoService(Dependencies{Registrar: reg})
	if err := s.RegisterProtocol(); err != nil || !s.State().ProtocolRegistered {
		t.Fatalf("RegisterProtocol: err = %v, registered = %v", err, s.State().ProtocolRegistered)
	}
	// Another program takes the links over; Disable must refuse, and the
	// window must stop claiming them.
	reg.registered = false
	reg.other = `"C:\Potato Tools\potato.exe" link "%1"`
	reg.unregisterErr = protocol.ErrNotOwner
	if err := s.UnregisterProtocol(); !errors.Is(err, protocol.ErrNotOwner) {
		t.Fatalf("UnregisterProtocol = %v, want ErrNotOwner", err)
	}
	if s.State().ProtocolRegistered {
		t.Fatal("window still claims links another program holds")
	}
	if got := describeHolder(`"D:\Old\potato-ui.exe" "%1"`, false); !strings.Contains(got, "another copy") {
		t.Fatalf("holder for another companion = %q", got)
	}
	if got := s.State().ProtocolHolder; !strings.Contains(got, "potato install") {
		t.Fatalf("holder = %q, want the CLI named", got)
	}
	// Enable takes the links back, and nobody else is named any more.
	if err := s.RegisterProtocol(); err != nil {
		t.Fatalf("RegisterProtocol: %v", err)
	}
	if got := s.State(); !got.ProtocolRegistered || got.ProtocolHolder != "" {
		t.Fatalf("after Enable: registered = %v, holder = %q", got.ProtocolRegistered, got.ProtocolHolder)
	}
	if got := describeHolder(`"C:\Other\other.exe" "%1"`, false); !strings.Contains(got, "other.exe") {
		t.Fatalf("holder for a foreign program = %q", got)
	}
}

func TestLinkDuringJoinLeavesItAlone(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := testInvite(t)
	if err := s.StartJoin(link); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinEvent(forwarding)
	waitFor(t, "join ready", func() bool { return s.State().Join.Phase == PhaseReady })
	s.PresentInvite("potato://join/not-valid")
	s.PresentInvite(testInvite(t))
	_ = s.StartJoin("potato://join/not-valid")
	got := s.State()
	if got.Join.Phase != PhaseReady || got.Invite != link {
		t.Fatalf("running join disturbed: phase = %q, invite changed = %v", got.Join.Phase, got.Invite != link)
	}
}

func appLink(t *testing.T, app string, tcp, udp []uint16) string {
	t.Helper()
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	return invite.Format(ci.Addr(), app, tcp, udp, 0)
}

func TestPreviewInvite(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := appLink(t, "", []uint16{7777, 8080}, nil)
	got := s.PreviewInvite(link)
	inv, _ := invite.Parse(link)
	if got.Text != link || got.TCP != "7777, 8080" || got.UDP != "none" || got.HostID != joinplan.HostID(inv.Addr) || got.App != "" || got.Error != "" {
		t.Fatalf("untagged preview: %+v", got)
	}
	// Text around the link, as pasted from chat, previews the same invite.
	if got := s.PreviewInvite("join me: " + link + " !"); got.HostID != joinplan.HostID(inv.Addr) {
		t.Fatalf("pasted message preview: %+v", got)
	}

	got = s.PreviewInvite(appLink(t, "jellyfin", []uint16{8096}, nil))
	if got.App != "Jellyfin" || got.Then != "open http://127.0.0.1:8096/ in your browser" || got.UDP != "none" {
		t.Fatalf("jellyfin preview: %+v", got)
	}
	got = s.PreviewInvite(appLink(t, "unknown-game", nil, []uint16{19132}))
	if len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "doesn't know") {
		t.Fatalf("unknown app notes: %q", got.Notes)
	}
	got = s.PreviewInvite("potato://join/not-valid")
	if got.Error == "" || got.HostID != "" || got.TCP != "" {
		t.Fatalf("bad invite preview: %+v", got)
	}
	if got := s.PreviewInvite("  "); got.Error != "" || got.HostID != "" {
		t.Fatalf("empty box preview: %+v", got)
	}
	// Previewing changes nothing.
	if st := s.State(); st.Invite != "" || st.Join.Phase != PhaseIdle || r.joinStarts != 0 {
		t.Fatalf("preview changed state: %+v, starts %d", st, r.joinStarts)
	}
}

func TestLinkBadgeOnlyForTheLinkJoined(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	s.PresentInvite(testInvite(t))
	if !s.State().InviteFromLink {
		t.Fatal("clicked link not marked")
	}
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatal(err)
	}
	if s.State().InviteFromLink {
		t.Error("a pasted invite joined after a click is still marked as the link")
	}
}

func TestDamagedTaggedInviteRefused(t *testing.T) {
	good := appLink(t, "factorio", nil, []uint16{34197})
	damaged, _, _ := strings.Cut(good, "&tcp=")
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	s.PresentInvite(damaged)
	got := s.State()
	if got.Join.Phase != PhaseError || !strings.Contains(got.Join.Message, "fresh invite") {
		t.Fatalf("damaged invite presented as %+v", got)
	}
	// The companion can't pass port flags, so it doesn't suggest them.
	if strings.Contains(got.Join.Message, "-tcp") {
		t.Errorf("message suggests flags: %q", got.Join.Message)
	}
	if err := s.StartJoin(damaged); !errors.Is(err, joinplan.ErrDamaged) || r.joinStarts != 0 {
		t.Fatalf("StartJoin: %v, starts %d", err, r.joinStarts)
	}
}

func TestJoinRequiresValidInviteAndDoesNotAutoStart(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := testInvite(t)
	s.PresentInvite(link)
	if r.joinStarts != 0 {
		t.Fatal("PresentInvite started networking")
	}
	if got := s.State().Join.Message; got == "" {
		t.Fatal("presented invite did not produce confirmation message")
	}
	if err := s.StartJoin("potato://join/not-valid"); err == nil {
		t.Fatal("invalid invite started")
	}
	if r.joinStarts != 0 {
		t.Fatal("invalid invite reached runner")
	}
}

func TestJoinLifecycleSetsAccess(t *testing.T) {
	for name, tc := range map[string]struct {
		link        string
		label, text string
	}{
		"untagged": {testInvite(t), "Launcher address", "127.0.0.1:6969"},
		"fika":     {appLink(t, "fika", []uint16{6969}, []uint16{25565}), "SPT launcher address", "127.0.0.1:6969"},
		"jellyfin": {appLink(t, "jellyfin", []uint16{8096}, nil), "Browser address", "http://127.0.0.1:8096/"},
		"factorio": {appLink(t, "factorio", nil, []uint16{34197}), "Factorio address", "127.0.0.1:34197"},
		"custom":   {appLink(t, "custom", []uint16{7777}, nil), "TCP address", "127.0.0.1:7777"},
		"unknown":  {appLink(t, "unknown-game", nil, []uint16{19132, 19133}), "Addresses", "UDP 127.0.0.1:19132, UDP 127.0.0.1:19133"},
	} {
		r := &fakeRunner{}
		s := NewPotatoService(Dependencies{Runner: r})
		if err := s.StartJoin(tc.link); err != nil {
			t.Fatalf("%s: StartJoin: %v", name, err)
		}
		r.joinEvent(forwarding)
		waitFor(t, "join ready", func() bool { return s.State().Join.Phase == PhaseReady })
		j := s.State().Join
		if j.AccessLabel != tc.label || j.Access != tc.text {
			t.Errorf("%s: access %q %q, want %q %q", name, j.AccessLabel, j.Access, tc.label, tc.text)
		}
		if name != "untagged" && j.AccessHelp == "" {
			t.Errorf("%s: no directions", name)
		}
		s.StopJoin(s.State().Join.Run)
		r.joinProc.waitCh <- errors.New("killed")
		waitFor(t, "join idle", func() bool { return s.State().Join.Phase == PhaseIdle })
		if j := s.State().Join; j.Access != "" {
			t.Errorf("%s: access kept after stop: %q", name, j.Access)
		}
	}
}

func TestNoPortInviteRefused(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(appLink(t, "custom", nil, nil)); !errors.Is(err, joinplan.ErrNoPorts) || r.joinStarts != 0 {
		t.Fatalf("StartJoin: %v, starts %d", err, r.joinStarts)
	}
}

type memorySettings struct {
	value settings.Settings
	saves int
}

func (m *memorySettings) Load() (settings.Settings, error) { return m.value, nil }
func (m *memorySettings) Save(s settings.Settings) error {
	m.value = s
	m.saves++
	return nil
}

type memoryClipboard struct{ text string }

func (m *memoryClipboard) SetText(text string) bool { m.text = text; return true }

func TestThemeClipboardAndHostCommandValidation(t *testing.T) {
	store := &memorySettings{value: settings.Default()}
	clip := &memoryClipboard{}
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r, Settings: store, Clipboard: clip})
	if err := s.SetTheme(settings.ThemeEmber); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	if store.saves != 1 || s.State().Theme != settings.ThemeEmber {
		t.Fatalf("theme not persisted: saves=%d state=%q", store.saves, s.State().Theme)
	}
	if err := s.SetTheme("other"); err == nil {
		t.Fatal("invalid theme accepted")
	}
	if !s.CopyText("hello") || clip.text != "hello" {
		t.Fatalf("clipboard text = %q", clip.text)
	}
	if err := s.SendHostCommand(s.State().Host.Run, "help"); err == nil {
		t.Fatal("host command succeeded while stopped")
	}
}

func TestBlockedCommandDoesNotFreezeTheWindow(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.hostProc.block = make(chan struct{})
	sent := make(chan error, 1)
	go func() { sent <- s.SendHostCommand(s.State().Host.Run, "list") }()
	waitFor(t, "the write to block", func() bool { return r.hostProc.blocked.Load() == 1 })

	// While the CLI isn't reading, state and Stop must still work.
	done := make(chan struct{})
	go func() {
		s.State()
		s.StopHost(s.State().Host.Run)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked console write froze the service")
	}
	// potato ends without reading it: the command fails, rather than
	// waiting for an answer that won't come.
	close(r.hostProc.block)
	r.hostProc.waitCh <- nil
	if err := <-sent; err == nil || !strings.Contains(err.Error(), "stopped before running") {
		t.Fatalf("SendHostCommand = %v", err)
	}
	if err := s.SendHostCommand(s.State().Host.Run, "allow "+strings.Repeat("x", maxHostCommand)); err == nil {
		t.Fatal("oversized command accepted")
	}
}

// A command potato never answers fails after commandWait instead of
// holding the button forever; a late answer is then ignored.
func TestCommandWithoutAnswer(t *testing.T) {
	old := commandWait
	commandWait = 50 * time.Millisecond
	t.Cleanup(func() { commandWait = old })
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	if err := s.SendHostCommand(s.State().Host.Run, "list"); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Fatalf("SendHostCommand = %v", err)
	}
	r.hostEvent(&stream.Ack{Type: stream.TypeAck, ID: "1", Message: "late"})

	// Nor does an answer from an earlier run reach a new run's command,
	// though IDs start again at 1.
	r.mu.Lock()
	earlier := r.hostOut
	r.mu.Unlock()
	r.hostProc.waitCh <- nil
	waitFor(t, "the run to end", func() bool { return s.State().Host.Phase != PhaseStarting })
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.answerHost(func(string) *stream.Ack {
		earlier.Event(&stream.Ack{Type: stream.TypeAck, ID: "1", Error: &stream.Error{Message: "stale"}})
		return &stream.Ack{Message: "fresh"}
	})
	if err := s.SendHostCommand(s.State().Host.Run, "list"); err != nil {
		t.Fatalf("SendHostCommand: %v", err)
	}
}

type stoppingRunner struct {
	fakeRunner
	s *PotatoService
}

// StartHost presses Stop before the process exists, as a fast click would.
func (r *stoppingRunner) StartHost(ctx context.Context, opts HostOptions, out Output) (HostProcess, error) {
	r.s.StopHost(r.s.State().Host.Run)
	return nil, ctx.Err()
}

func TestStopDuringStartIsNotAnError(t *testing.T) {
	r := &stoppingRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	r.s = s
	if err := s.StartHost(); err == nil {
		t.Fatal("StartHost succeeded")
	}
	if got := s.State().Host; got.Phase != PhaseIdle {
		t.Fatalf("host state = %+v, want idle", got)
	}
}

func TestHostingEventDoesNotUndoStopping(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	s.StopHost(s.State().Host.Run)
	r.hostEvent(hostingEvent(testInvite(t)))
	if got := s.State().Host; got.Phase != PhaseStopping || got.Invite != "" {
		t.Fatalf("host state = %+v, want stopping without an invite", got)
	}
}

func TestJoinPassesOnlyTheLink(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := testInvite(t)
	if err := s.StartJoin("- join me: " + link + ".\nsee you tonight"); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	if r.joinInvite != link {
		t.Fatalf("CLI argument = %q, want the link alone", r.joinInvite)
	}
	if _, err := joinArgument("-open " + strings.TrimPrefix(link, "potato://join/")); err == nil {
		t.Fatal("text starting with a dash accepted")
	}
}

type failingSettings struct {
	memorySettings
	loadErr error
}

func (f *failingSettings) Load() (settings.Settings, error) { return settings.Default(), f.loadErr }

func TestSettingsWarningClearsAfterSave(t *testing.T) {
	store := &failingSettings{loadErr: errors.New("settings.json is corrupt")}
	s := NewPotatoService(Dependencies{Settings: store})
	if s.State().SettingsWarning == "" {
		t.Fatal("no warning for a corrupt settings file")
	}
	if err := s.SetTheme(settings.ThemeDark); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	if got := s.State().SettingsWarning; got != "" {
		t.Fatalf("warning kept after a good save: %q", got)
	}
}

// A join says where it stands: its ID while it waits for approval, then
// forwarding, then a lost connection, and the stopped event's error.
// Why a run ended: a stream this window rejected explains it better than
// potato's last log line (which is about being stopped for it), and a run
// that ends unasked with no stopped event failed.
func TestRunEndReasons(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartHost(); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	r.emitHost("stdin closed (input closed); stopping")
	r.hostProc.waitCh <- &brokenStream{errors.New("potato.exe (v2) doesn't match this window")}
	waitFor(t, "host error", func() bool { return s.State().Host.Phase == PhaseError })
	if got := s.State().Host.Message; got != "potato.exe (v2) doesn't match this window" {
		t.Fatalf("message = %q", got)
	}

	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinProc.waitCh <- nil
	waitFor(t, "join error", func() bool { return s.State().Join.Phase == PhaseError })
	if got := s.State().Join.Message; got != "potato ended without saying why" {
		t.Fatalf("message = %q", got)
	}

	// A clean stopped event, though, is a clean end.
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinEvent(&stream.Stopped{Type: stream.TypeStopped})
	r.joinProc.waitCh <- nil
	waitFor(t, "join idle", func() bool { return s.State().Join.Phase == PhaseIdle })
}

// A path reported before forwarding starts isn't lost.
func TestJoinKeepsAnEarlyPath(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateConnected})
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateDirect, Path: "198.51.100.7:41641"})
	r.joinEvent(forwarding)
	if got := s.State().Join; got.Phase != PhaseReady || !strings.Contains(got.Message, "direct") {
		t.Fatalf("join = %+v", got)
	}
}

func TestJoinFollowsEvents(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.joinEvent(&stream.Joining{Type: stream.TypeJoining, ID: "f00dcafe12345678"})
	r.joinEvent(&stream.Waiting{Type: stream.TypeWaiting, ID: "f00dcafe12345678"})
	if got := s.State().Join; got.Phase != PhaseStarting || !strings.Contains(got.Message, "f00dcafe12345678") {
		t.Fatalf("waiting: %+v", got)
	}
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateConnected})
	r.joinEvent(forwarding)
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateDirect, Path: "198.51.100.7:41641"})
	if got := s.State().Join; got.Phase != PhaseReady || !strings.Contains(got.Message, "direct") || got.Access == "" {
		t.Fatalf("forwarding: %+v", got)
	}
	r.joinEvent(&stream.Connection{Type: stream.TypeConnection, State: stream.StateLost})
	if got := s.State().Join; got.Phase != PhaseReady || !strings.Contains(got.Message, "lost") {
		t.Fatalf("lost: %+v", got)
	}
	r.joinEvent(&stream.Stopped{Type: stream.TypeStopped, Error: &stream.Error{Code: "port-busy", Message: "TCP port 6969 is already in use"}})
	r.joinProc.waitCh <- errors.New("exit status 1")
	waitFor(t, "join error", func() bool { return s.State().Join.Phase == PhaseError })
	if got := s.State().Join.Message; got != "TCP port 6969 is already in use" {
		t.Fatalf("message = %q", got)
	}

	// Events from an earlier run don't touch the next one.
	old := r.joinOut
	if err := s.StartJoin(testInvite(t)); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	old.Event(forwarding)
	if got := s.State().Join.Phase; got != PhaseStarting {
		t.Fatalf("a stale event moved the new run to %q", got)
	}
}

type brokenRegistrar struct {
	fakeRegistrar
	err error
}

func (b *brokenRegistrar) Holder() (string, bool, error) {
	if b.err != nil {
		return "", false, b.err
	}
	return b.fakeRegistrar.Holder()
}

// If the registry can't be re-read after a click, the window must not keep
// showing what it read before.
func TestUnreadableRegistrationClearsClaims(t *testing.T) {
	reg := &brokenRegistrar{}
	reg.other = `"C:\Potato Tools\potato.exe" link "%1"`
	s := NewPotatoService(Dependencies{Registrar: reg})
	if s.State().ProtocolHolder == "" {
		t.Fatal("holder not shown at startup")
	}
	reg.err = errors.New("access denied")
	_ = s.RegisterProtocol()
	got := s.State()
	if got.ProtocolRegistered || got.ProtocolHolder != "" || got.RegistrationWarning == "" {
		t.Fatalf("after an unreadable registry: registered = %v, holder = %q, warning = %q",
			got.ProtocolRegistered, got.ProtocolHolder, got.RegistrationWarning)
	}
}

func TestPresentSameInviteIncrementsSeq(t *testing.T) {
	s := NewPotatoService(Dependencies{})
	inv := testInvite(t)
	s.PresentInvite(inv)
	first := s.State().InviteSeq
	s.PresentInvite(inv)
	second := s.State().InviteSeq
	if first == 0 || second <= first {
		t.Fatalf("InviteSeq = %d then %d; want strictly increasing", first, second)
	}
}

func TestRedactInvitesCaseInsensitiveAndBareAddr(t *testing.T) {
	got := redactInvites("link POTATO://join/tcSecret123456789012345 and bare tcAbCdEfGhIjKlMnOpQrStUvWx_-12")
	if strings.Contains(got, "Secret") || strings.Contains(got, "AbCdEf") {
		t.Fatalf("redactInvites leaked secret: %q", got)
	}
}

type failingSettingsStore struct{ err error }

func (f failingSettingsStore) Load() (settings.Settings, error) { return settings.Default(), nil }
func (f failingSettingsStore) Save(settings.Settings) error     { return f.err }

func TestLogErrorsStripPaths(t *testing.T) {
	// SetTheme must not leak file paths from PathError or LinkError.
	s := NewPotatoService(Dependencies{Settings: failingSettingsStore{
		err: &os.LinkError{Op: "rename", Old: `C:\secret-dir\.settings.tmp`, New: `C:\secret-dir\settings.json`, Err: errors.New("access denied")},
	}})
	if err := s.SetTheme(settings.ThemeDark); err == nil || strings.Contains(err.Error(), "secret-dir") {
		t.Fatalf("SetTheme error leaked path: %v", err)
	}

	// UnregisterProtocol must not quote another handler's executable path.
	reg := &fakeRegistrar{
		other:         `"C:\secret-dir\other.exe" "%1"`,
		unregisterErr: fmt.Errorf(`%w ("C:\secret-dir\other.exe" "%%1"); not removing it`, protocol.ErrNotOwner),
	}
	s2 := NewPotatoService(Dependencies{Registrar: reg})
	err := s2.UnregisterProtocol()
	if !errors.Is(err, protocol.ErrNotOwner) || strings.Contains(err.Error(), "secret-dir") {
		t.Fatalf("UnregisterProtocol error leaked path: %v", err)
	}
}
