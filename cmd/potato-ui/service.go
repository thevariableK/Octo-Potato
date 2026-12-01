package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/protocol"
	"github.com/thevariableK/Octo-Potato/internal/settings"
)

const (
	PhaseIdle     = "idle"
	PhaseStarting = "starting"
	PhaseReady    = "ready"
	PhaseStopping = "stopping"
	PhaseError    = "error"
)

// ThemeOption is one user-selectable visual theme.
type ThemeOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// TunnelState describes one host or join process in the UI.
type TunnelState struct {
	Phase           string `json:"phase"`
	Message         string `json:"message,omitempty"`
	Invite          string `json:"invite,omitempty"`
	LauncherAddress string `json:"launcherAddress,omitempty"`
}

// UIState is the complete state rendered by the frontend.
type UIState struct {
	Theme               string        `json:"theme"`
	Themes              []ThemeOption `json:"themes"`
	ProtocolRegistered  bool          `json:"protocolRegistered"`
	ProtocolSupported   bool          `json:"protocolSupported"`
	Invite              string        `json:"invite"`
	InviteFromLink      bool          `json:"inviteFromLink"`
	Host                TunnelState   `json:"host"`
	Join                TunnelState   `json:"join"`
	PendingFriends      []string      `json:"pendingFriends"`
	SettingsWarning     string        `json:"settingsWarning,omitempty"`
	RegistrationWarning string        `json:"registrationWarning,omitempty"`
}

// LogEntry is a process output line forwarded to the frontend.
type LogEntry struct {
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// SettingsStore persists user preferences.
type SettingsStore interface {
	Load() (settings.Settings, error)
	Save(settings.Settings) error
}

// Registrar controls potato:// registration.
type Registrar interface {
	Register() error
	Unregister() error
	Registered() (bool, error)
}

// Clipboard sets clipboard text.
type Clipboard interface {
	SetText(string) bool
}

// Dependencies are the service's replaceable platform and process edges.
type Dependencies struct {
	Runner    Runner
	Settings  SettingsStore
	Registrar Registrar
	Clipboard Clipboard
	EmitState func(UIState)
	EmitLog   func(LogEntry)
}

// PotatoService is the bound backend service for the desktop UI.
type PotatoService struct {
	deps Dependencies

	mu         sync.Mutex
	state      UIState
	nextID     int64
	hostID     int64
	joinID     int64
	hostCancel context.CancelFunc
	joinCancel context.CancelFunc
	hostProc   HostProcess
}

var themeOptions = []ThemeOption{
	{ID: settings.ThemeDitherfield, Label: "Ditherfield Sunset"},
	{ID: settings.ThemeEmber, Label: "Ember Glass"},
	{ID: settings.ThemeDark, Label: "Dark Glass"},
	{ID: settings.ThemeRetro95, Label: "Retro 95"},
}

var (
	inviteLinkPattern = regexp.MustCompile(`potato://join/\S+`)
	pendingPattern    = regexp.MustCompile(`friend\s+([^\s]+)\s+wants to join`)
	forwardingPattern = regexp.MustCompile(`Forwarding TCP`)
)

// NewPotatoService constructs the UI controller and loads persisted state.
func NewPotatoService(deps Dependencies) *PotatoService {
	s := &PotatoService{deps: deps}
	s.state = UIState{
		Theme:             settings.Default().Theme,
		Themes:            append([]ThemeOption(nil), themeOptions...),
		ProtocolSupported: true,
		Host:              TunnelState{Phase: PhaseIdle},
		Join:              TunnelState{Phase: PhaseIdle},
		PendingFriends:    []string{},
	}
	if deps.Settings != nil {
		loaded, err := deps.Settings.Load()
		s.state.Theme = loaded.Theme
		if err != nil {
			s.state.SettingsWarning = err.Error()
		}
	}
	if deps.Registrar != nil {
		registered, err := deps.Registrar.Registered()
		if errors.Is(err, protocol.ErrUnsupported) {
			s.state.ProtocolSupported = false
		} else if err != nil {
			s.state.RegistrationWarning = err.Error()
		} else {
			s.state.ProtocolRegistered = registered
		}
	}
	return s
}

func (s *PotatoService) snapshotLocked() UIState {
	out := s.state
	out.Themes = append([]ThemeOption(nil), s.state.Themes...)
	out.PendingFriends = append([]string(nil), s.state.PendingFriends...)
	return out
}

func (s *PotatoService) emit(state UIState) {
	if s.deps.EmitState != nil {
		s.deps.EmitState(state)
	}
}

func (s *PotatoService) update(fn func(*UIState)) {
	s.mu.Lock()
	fn(&s.state)
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// State returns the current UI state.
func (s *PotatoService) State() UIState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *PotatoService) emitLog(scope, message string) {
	if s.deps.EmitLog != nil {
		s.deps.EmitLog(LogEntry{Scope: scope, Message: message})
	}
}

func containsString(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func removeString(xs []string, x string) []string {
	out := xs[:0]
	for _, v := range xs {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

func cleanInviteLink(s string) string {
	return strings.TrimRight(s, ".,;)]}\"'")
}

func (s *PotatoService) currentHost(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostID == id
}

func (s *PotatoService) handleHostLine(id int64, line string) {
	s.emitLog("host", line)
	link := cleanInviteLink(inviteLinkPattern.FindString(line))
	pending := ""
	if m := pendingPattern.FindStringSubmatch(line); len(m) == 2 {
		pending = strings.TrimRight(m[1], ".;")
	}
	if link == "" && pending == "" {
		return
	}
	s.mu.Lock()
	if s.hostID == id {
		if link != "" && s.state.Host.Invite == "" {
			s.state.Host = TunnelState{Phase: PhaseReady, Message: "tunnel ready", Invite: link}
		}
		if pending != "" && !containsString(s.state.PendingFriends, pending) {
			s.state.PendingFriends = append(s.state.PendingFriends, pending)
		}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// StartHost starts hosting through the current potato CLI.
func (s *PotatoService) StartHost() error {
	if s.deps.Runner == nil {
		return errors.New("potato CLI runner is unavailable")
	}
	s.mu.Lock()
	if s.hostCancel != nil {
		s.mu.Unlock()
		return errors.New("hosting is already running")
	}
	s.nextID++
	id := s.nextID
	ctx, cancel := context.WithCancel(context.Background())
	s.hostCancel = cancel
	s.hostID = id
	s.state.Host = TunnelState{Phase: PhaseStarting, Message: "starting potato host"}
	s.state.PendingFriends = []string{}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartHost(ctx, func(line string) { s.handleHostLine(id, line) })
	if err != nil {
		cancel()
		s.finishHost(id, ctx, err)
		return err
	}
	s.mu.Lock()
	if s.hostID == id {
		s.hostProc = proc
	} else {
		proc = nil
	}
	s.mu.Unlock()
	if proc == nil {
		return errors.New("hosting was stopped")
	}
	go func() { s.finishHost(id, ctx, proc.Wait()) }()
	return nil
}

func (s *PotatoService) finishHost(id int64, ctx context.Context, err error) {
	s.mu.Lock()
	if s.hostID != id {
		s.mu.Unlock()
		return
	}
	s.hostID = 0
	s.hostCancel = nil
	s.hostProc = nil
	s.state.PendingFriends = []string{}
	if err != nil && ctx.Err() == nil {
		s.state.Host = TunnelState{Phase: PhaseError, Message: err.Error()}
	} else {
		s.state.Host = TunnelState{Phase: PhaseIdle}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// StopHost requests host shutdown.
func (s *PotatoService) StopHost() {
	s.mu.Lock()
	if s.hostCancel != nil {
		s.hostCancel()
		s.state.Host.Phase = PhaseStopping
		s.state.Host.Message = "stopping"
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

func (s *PotatoService) sendHostCommandLocked(command string) error {
	if s.hostProc == nil {
		return errors.New("hosting is not running")
	}
	return s.hostProc.Send(command)
}

// SendHostCommand sends one command to the host CLI's approval console.
func (s *PotatoService) SendHostCommand(command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("host command is empty")
	}
	if strings.ContainsAny(command, "\r\n") {
		return errors.New("host command must be one line")
	}
	s.mu.Lock()
	err := s.sendHostCommandLocked(command)
	s.mu.Unlock()
	return err
}

func (s *PotatoService) answerFriend(id, verb string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("invalid friend ID %q", id)
	}
	s.mu.Lock()
	err := s.sendHostCommandLocked(verb + " " + id)
	if err == nil {
		s.state.PendingFriends = removeString(s.state.PendingFriends, id)
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	if err == nil {
		s.emit(state)
	}
	return err
}

// ApproveFriend approves a pending friend through the host CLI.
func (s *PotatoService) ApproveFriend(id string) error {
	return s.answerFriend(id, "allow")
}

// DenyFriend denies a pending friend through the host CLI.
func (s *PotatoService) DenyFriend(id string) error {
	return s.answerFriend(id, "deny")
}

func launcherAddress(inv invite.Invite) string {
	tcp := inv.TCP
	if !inv.HasPorts {
		tcp = []uint16{6969}
	}
	backend := inv.BackendPort(tcp)
	if backend == 0 {
		return ""
	}
	return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), backend).String()
}

func (s *PotatoService) handleJoinLine(id int64, inv invite.Invite, line string) {
	s.emitLog("join", line)
	if !forwardingPattern.MatchString(line) {
		return
	}
	s.mu.Lock()
	if s.joinID == id && s.state.Join.Phase == PhaseStarting {
		s.state.Join = TunnelState{Phase: PhaseReady, Message: "forwarding", LauncherAddress: launcherAddress(inv)}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// StartJoin validates inviteText and starts the CLI only after this explicit
// confirmation action. Presenting a URI never calls this method by itself.
func (s *PotatoService) StartJoin(inviteText string) error {
	inv, err := invite.Parse(inviteText)
	if err != nil {
		s.update(func(state *UIState) {
			state.Invite = inviteText
			state.InviteFromLink = false
			state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
		})
		return err
	}
	if s.deps.Runner == nil {
		return errors.New("potato CLI runner is unavailable")
	}
	s.mu.Lock()
	if s.joinCancel != nil {
		s.mu.Unlock()
		return errors.New("joining is already running")
	}
	s.nextID++
	id := s.nextID
	ctx, cancel := context.WithCancel(context.Background())
	s.joinCancel = cancel
	s.joinID = id
	s.state.Invite = inviteText
	s.state.Join = TunnelState{Phase: PhaseStarting, Message: "connecting; host approval may be required"}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartJoin(ctx, inviteText, func(line string) { s.handleJoinLine(id, inv, line) })
	if err != nil {
		cancel()
		s.finishJoin(id, ctx, err)
		return err
	}
	go func() { s.finishJoin(id, ctx, proc.Wait()) }()
	return nil
}

func (s *PotatoService) finishJoin(id int64, ctx context.Context, err error) {
	s.mu.Lock()
	if s.joinID != id {
		s.mu.Unlock()
		return
	}
	s.joinID = 0
	s.joinCancel = nil
	if err != nil && ctx.Err() == nil {
		s.state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
	} else {
		s.state.Join = TunnelState{Phase: PhaseIdle}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// StopJoin requests join forwarding shutdown.
func (s *PotatoService) StopJoin() {
	s.mu.Lock()
	if s.joinCancel != nil {
		s.joinCancel()
		s.state.Join.Phase = PhaseStopping
		s.state.Join.Message = "stopping"
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// PresentInvite stores an externally launched invite for confirmation. It is
// deliberately side-effect free with respect to networking.
func (s *PotatoService) PresentInvite(inviteText string) {
	_, err := invite.Parse(inviteText)
	s.update(func(state *UIState) {
		state.Invite = inviteText
		state.InviteFromLink = true
		if err != nil {
			state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
		} else if state.Join.Phase == PhaseIdle || state.Join.Phase == PhaseError {
			state.Join = TunnelState{Phase: PhaseIdle, Message: "invite ready; press Join Server"}
		}
	})
}

// SetTheme validates and persists the selected visual theme.
func (s *PotatoService) SetTheme(theme string) error {
	if !settings.ValidTheme(theme) {
		return fmt.Errorf("invalid theme %q", theme)
	}
	if s.deps.Settings != nil {
		if err := s.deps.Settings.Save(settings.Settings{Theme: theme}); err != nil {
			return err
		}
	}
	s.update(func(state *UIState) { state.Theme = theme })
	return nil
}

// RegisterProtocol enables potato:// links for the current user.
func (s *PotatoService) RegisterProtocol() error {
	if s.deps.Registrar == nil {
		return protocol.ErrUnsupported
	}
	if err := s.deps.Registrar.Register(); err != nil {
		return err
	}
	s.update(func(state *UIState) {
		state.ProtocolRegistered = true
		state.RegistrationWarning = ""
	})
	return nil
}

// UnregisterProtocol disables potato:// links for the current user.
func (s *PotatoService) UnregisterProtocol() error {
	if s.deps.Registrar == nil {
		return protocol.ErrUnsupported
	}
	if err := s.deps.Registrar.Unregister(); err != nil {
		return err
	}
	s.update(func(state *UIState) {
		state.ProtocolRegistered = false
		state.RegistrationWarning = ""
	})
	return nil
}

// CopyText copies text through the platform clipboard.
func (s *PotatoService) CopyText(text string) bool {
	return s.deps.Clipboard != nil && s.deps.Clipboard.SetText(text)
}

// ServiceShutdown cancels active child processes when Wails shuts down.
func (s *PotatoService) ServiceShutdown() error {
	s.StopHost()
	s.StopJoin()
	return nil
}
