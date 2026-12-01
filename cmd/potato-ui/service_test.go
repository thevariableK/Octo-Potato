package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/settings"
)

type fakeProcess struct {
	waitCh   chan error
	mu       sync.Mutex
	commands []string
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{waitCh: make(chan error, 1)}
}

func (p *fakeProcess) Wait() error { return <-p.waitCh }

func (p *fakeProcess) Send(command string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commands = append(p.commands, command)
	return nil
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
	hostLine     func(string)
	joinLine     func(string)
	joinInvite   string
	hostStarts   int
	joinStarts   int
	startHostErr error
	startJoinErr error
}

func (r *fakeRunner) StartHost(ctx context.Context, onLine func(string)) (HostProcess, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostStarts++
	if r.startHostErr != nil {
		return nil, r.startHostErr
	}
	r.hostProc = newFakeProcess()
	r.hostLine = onLine
	return r.hostProc, nil
}

func (r *fakeRunner) StartJoin(ctx context.Context, inviteText string, onLine func(string)) (Process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.joinStarts++
	r.joinInvite = inviteText
	if r.startJoinErr != nil {
		return nil, r.startJoinErr
	}
	r.joinProc = newFakeProcess()
	r.joinLine = onLine
	return r.joinProc, nil
}

func (r *fakeRunner) emitHost(line string) {
	r.mu.Lock()
	fn := r.hostLine
	r.mu.Unlock()
	fn(line)
}

func (r *fakeRunner) emitJoin(line string) {
	r.mu.Lock()
	fn := r.joinLine
	r.mu.Unlock()
	fn(line)
}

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
	return invite.Format(ci.Addr(), []uint16{6969}, []uint16{25565}, 6969)
}

func TestHostLifecycleParsesInviteAndApprovals(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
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
	r.emitHost("  " + link + "  ")
	waitFor(t, "host ready", func() bool { return s.State().Host.Phase == PhaseReady })
	if got := s.State().Host.Invite; got != link {
		t.Fatalf("invite = %q, want %q", got, link)
	}

	r.emitHost("friend abcdef123456 wants to join. Type `allow abcdef123456 [name]`")
	waitFor(t, "pending friend", func() bool { return len(s.State().PendingFriends) == 1 })
	if err := s.ApproveFriend("abcdef123456"); err != nil {
		t.Fatalf("ApproveFriend: %v", err)
	}
	cmds := r.hostProc.sent()
	if len(cmds) != 1 || cmds[0] != "allow abcdef123456" {
		t.Fatalf("commands = %v", cmds)
	}
	if got := s.State().PendingFriends; len(got) != 0 {
		t.Fatalf("pending friends = %v", got)
	}

	s.StopHost()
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

func TestJoinLifecycleSetsLauncherAddress(t *testing.T) {
	r := &fakeRunner{}
	s := NewPotatoService(Dependencies{Runner: r})
	link := testInvite(t)
	if err := s.StartJoin(link); err != nil {
		t.Fatalf("StartJoin: %v", err)
	}
	r.emitJoin("Forwarding TCP 6969 and UDP 25565 on 127.0.0.1.")
	waitFor(t, "join ready", func() bool { return s.State().Join.Phase == PhaseReady })
	if got := s.State().Join.LauncherAddress; got != "127.0.0.1:6969" {
		t.Fatalf("launcher address = %q", got)
	}
	s.StopJoin()
	r.joinProc.waitCh <- errors.New("killed")
	waitFor(t, "join idle", func() bool { return s.State().Join.Phase == PhaseIdle })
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
	if err := s.SendHostCommand("help"); err == nil {
		t.Fatal("host command succeeded while stopped")
	}
}
