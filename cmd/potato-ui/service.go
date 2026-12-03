package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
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
	Phase   string `json:"phase"`
	Message string `json:"message,omitempty"`
	Invite  string `json:"invite,omitempty"`
	// AccessLabel, Access and AccessHelp say what a joined friend uses
	// once forwarding works, from the same plan `potato join` follows: the
	// SPT launcher address, a browser address, or plain addresses.
	AccessLabel string `json:"accessLabel,omitempty"`
	Access      string `json:"access,omitempty"`
	AccessHelp  string `json:"accessHelp,omitempty"`
}

// InvitePreview is what joining some invite text would do. Error is set,
// and the rest empty, when the text can't be joined. Text is the text it
// describes, so the Join screen shows it only while the box still holds
// exactly that.
type InvitePreview struct {
	Text   string   `json:"text"`
	HostID string   `json:"hostID,omitempty"`
	App    string   `json:"app,omitempty"`
	TCP    string   `json:"tcp,omitempty"`
	UDP    string   `json:"udp,omitempty"`
	Then   string   `json:"then,omitempty"`
	Notes  []string `json:"notes,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// UIState is the complete state rendered by the frontend.
type UIState struct {
	Theme               string        `json:"theme"`
	Themes              []ThemeOption `json:"themes"`
	ProtocolRegistered  bool          `json:"protocolRegistered"`
	ProtocolHolder      string        `json:"protocolHolder,omitempty"`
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
	// Holder returns the command a clicked link runs now ("" if none) and
	// whether that is this program's own registration.
	Holder() (command string, mine bool, err error)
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
	// hostDone and joinDone are closed when that run has fully ended.
	hostDone chan struct{}
	joinDone chan struct{}
	// hostLast and joinLast hold the run's latest output line, which is the
	// CLI's own explanation when it exits with an error.
	hostLast string
	joinLast string
}

// shutdownWait bounds how long closing the window waits for the CLI
// processes to end.
const shutdownWait = 5 * time.Second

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
	// suppressedPattern is the CLI saying it stopped announcing join
	// requests (it limits how many it prints per minute).
	suppressedPattern = regexp.MustCompile(`more join requests weren't announced`)
	// listPendingPattern is a pending friend in the console's `list` output.
	listPendingPattern = regexp.MustCompile(`^\s+pending\s+(\S+)\s*$`)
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
		command, mine, err := deps.Registrar.Holder()
		if errors.Is(err, protocol.ErrUnsupported) {
			s.state.ProtocolSupported = false
		} else if err != nil {
			s.state.RegistrationWarning = err.Error()
		} else {
			s.state.ProtocolRegistered = mine
			s.state.ProtocolHolder = describeHolder(command, mine)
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

// redactInvites hides invite links in a line bound for the visible log. An
// invite is a bearer secret, and the log is the part of the window most
// likely to end up in a screenshot.
func redactInvites(line string) string {
	return inviteLinkPattern.ReplaceAllString(line, "potato://join/[hidden]")
}

// exitMessage explains a failed run: the CLI's last line says why, and the
// exit status alone ("exit status 1") does not.
func exitMessage(last string, err error) string {
	if last = strings.TrimSpace(last); last != "" {
		return last
	}
	return err.Error()
}

func portList(ports []uint16) string {
	if len(ports) == 0 {
		return "none"
	}
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(int(p))
	}
	return strings.Join(parts, ", ")
}

// joinBind is where `potato join` listens when the companion starts it.
var joinBind = netip.MustParseAddr("127.0.0.1")

// planInvite resolves pasted or clicked invite text the way `potato join`
// will, with no port flags: the companion never passes any.
func planInvite(text string) (joinplan.Plan, error) {
	inv, err := invite.Parse(text)
	if err != nil {
		return joinplan.Plan{}, err
	}
	return joinplan.Resolve(inv, invite.DefaultTCP, invite.DefaultUDP, nil)
}

// PreviewInvite says what joining text would do: the host ID, app, local
// ports, next step and notes, from the plan the CLI follows. It changes
// nothing. The Join screen asks again whenever the invite box changes, and
// keeps Join disabled until the preview for the box's exact text is shown,
// so nothing is joined unseen.
func (s *PotatoService) PreviewInvite(text string) InvitePreview {
	p := InvitePreview{Text: text}
	if strings.TrimSpace(text) == "" {
		return p
	}
	plan, err := planInvite(text)
	if err != nil {
		p.Error = err.Error()
		return p
	}
	p.HostID = joinplan.HostID(plan.Invite.Addr)
	p.App = plan.AppLabel()
	p.TCP, p.UDP = portList(plan.TCP), portList(plan.UDP)
	p.Then = plan.Then(joinBind)
	p.Notes = plan.Notes()
	return p
}

func (s *PotatoService) currentHost(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostID == id
}

func (s *PotatoService) handleHostLine(id int64, line string) {
	shown := redactInvites(line)
	s.emitLog("host", shown)
	link := cleanInviteLink(inviteLinkPattern.FindString(line))
	pending := ""
	if m := pendingPattern.FindStringSubmatch(line); len(m) == 2 {
		pending = strings.TrimRight(m[1], ".;")
	} else if m := listPendingPattern.FindStringSubmatch(line); len(m) == 2 {
		pending = m[1]
	}
	if suppressedPattern.MatchString(line) {
		// Requests the CLI didn't announce would get no Allow/Deny row.
		// Ask for the list, whose pending entries are read above. Not on
		// this goroutine: it delivers the CLI's output, and the CLI may be
		// waiting to write more before it reads.
		go func() {
			if s.currentHost(id) {
				_ = s.sendHostCommand("list")
			}
		}()
	}
	s.mu.Lock()
	if s.hostID == id && strings.TrimSpace(shown) != "" {
		s.hostLast = shown
	}
	if link == "" && pending == "" {
		s.mu.Unlock()
		return
	}
	if s.hostID == id {
		if link != "" && s.state.Host.Phase == PhaseStarting {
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
	s.hostDone = make(chan struct{})
	s.hostLast = ""
	s.state.Host = TunnelState{Phase: PhaseStarting, Message: "starting potato host"}
	s.state.PendingFriends = []string{}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartHost(ctx, func(line string) { s.handleHostLine(id, line) })
	if err != nil {
		// The process never started. Unless Stop was pressed meanwhile,
		// that is a failure to report.
		s.finishHost(id, ctx.Err() != nil, fmt.Errorf("couldn't start potato: %w", err))
		cancel()
		return err
	}
	s.mu.Lock()
	if s.hostID == id {
		s.hostProc = proc
	}
	s.mu.Unlock()
	go func() {
		err := proc.Wait()
		s.finishHost(id, ctx.Err() != nil, err)
		cancel()
	}()
	return nil
}

// finishHost records the end of run id. stopped says the run ended because
// it was asked to, in which case the exit error is expected.
func (s *PotatoService) finishHost(id int64, stopped bool, err error) {
	s.mu.Lock()
	if s.hostID != id {
		s.mu.Unlock()
		return
	}
	s.hostID = 0
	s.hostCancel = nil
	s.hostProc = nil
	close(s.hostDone)
	s.state.PendingFriends = []string{}
	if err != nil && !stopped {
		s.state.Host = TunnelState{Phase: PhaseError, Message: exitMessage(s.hostLast, err)}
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

// maxHostCommand bounds one console command. The CLI's console stops
// reading at a far longer line, which would end approvals for the session.
const maxHostCommand = 512

// sendHostCommand writes one line to the host CLI's console. The write
// happens outside the lock: the CLI may not be reading yet, and a blocked
// write must not freeze Stop or the rest of the window.
func (s *PotatoService) sendHostCommand(command string) error {
	if len(command) > maxHostCommand {
		return fmt.Errorf("host command is too long (over %d bytes)", maxHostCommand)
	}
	s.mu.Lock()
	proc := s.hostProc
	s.mu.Unlock()
	if proc == nil {
		return errors.New("hosting is not running")
	}
	return proc.Send(command)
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
	if err := s.sendHostCommand(command); err != nil {
		return err
	}
	// A typed allow, deny or kick answers a pending request too. Only a
	// full ID settles its row: the CLI resolves shorter prefixes against
	// friends this window doesn't know, and may refuse them as ambiguous.
	f := strings.Fields(command)
	if len(f) < 2 {
		return nil
	}
	switch strings.ToLower(f[0]) {
	case "allow", "approve", "deny", "block", "kick", "revoke":
		s.settlePending(strings.ToLower(f[1]))
	}
	return nil
}

// settlePending removes id's approval row, if it has one.
func (s *PotatoService) settlePending(id string) {
	s.mu.Lock()
	if !containsString(s.state.PendingFriends, id) {
		s.mu.Unlock()
		return
	}
	s.state.PendingFriends = removeString(s.state.PendingFriends, id)
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

func (s *PotatoService) answerFriend(id, verb string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("invalid friend ID %q", id)
	}
	if err := s.sendHostCommand(verb + " " + id); err != nil {
		return err
	}
	s.settlePending(id)
	return nil
}

// ApproveFriend approves a pending friend through the host CLI.
func (s *PotatoService) ApproveFriend(id string) error {
	return s.answerFriend(id, "allow")
}

// DenyFriend denies a pending friend through the host CLI.
func (s *PotatoService) DenyFriend(id string) error {
	return s.answerFriend(id, "deny")
}

func (s *PotatoService) handleJoinLine(id int64, plan joinplan.Plan, line string) {
	shown := redactInvites(line)
	s.emitLog("join", shown)
	s.mu.Lock()
	if s.joinID == id && strings.TrimSpace(shown) != "" {
		s.joinLast = shown
	}
	if !forwardingPattern.MatchString(line) {
		s.mu.Unlock()
		return
	}
	if s.joinID == id && s.state.Join.Phase == PhaseStarting {
		a := plan.Access(joinBind)
		s.state.Join = TunnelState{Phase: PhaseReady, Message: "forwarding", AccessLabel: a.Label, Access: a.Text, AccessHelp: a.Help}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// maxJoinArg keeps the invite well inside the Windows command-line limit.
const maxJoinArg = 4096

// joinArgument is what to pass to `potato join` for pasted text. The CLI
// takes it as one argument, so text around the link (a chat list marker
// like "- ", say) could read as a flag there; the link alone can't. Text
// without a usable link is passed whole, as the CLI can also find a bare
// address in it.
func joinArgument(inviteText string) (string, error) {
	arg := strings.TrimSpace(inviteText)
	if link := cleanInviteLink(inviteLinkPattern.FindString(arg)); link != "" {
		if _, err := invite.Parse(link); err == nil {
			arg = link
		}
	}
	if strings.HasPrefix(arg, "-") {
		return "", errors.New("paste only the invite link, without the text around it")
	}
	if len(arg) > maxJoinArg {
		return "", errors.New("that text is too long; paste only the invite link")
	}
	return arg, nil
}

// StartJoin validates inviteText and starts the CLI only after this explicit
// confirmation action. Presenting a URI never calls this method by itself.
func (s *PotatoService) StartJoin(inviteText string) error {
	plan, err := planInvite(inviteText)
	if err != nil {
		s.update(func(state *UIState) {
			if state.Join.Phase != PhaseIdle && state.Join.Phase != PhaseError {
				// A join is running; a bad second invite doesn't change it.
				return
			}
			state.Invite = inviteText
			state.InviteFromLink = false
			state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
		})
		return err
	}
	if s.deps.Runner == nil {
		return errors.New("potato CLI runner is unavailable")
	}
	joinArg, err := joinArgument(inviteText)
	if err != nil {
		return err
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
	s.joinDone = make(chan struct{})
	s.joinLast = ""
	// Still "from a link" only if it is the clicked link's text.
	s.state.InviteFromLink = s.state.InviteFromLink && s.state.Invite == inviteText
	s.state.Invite = inviteText
	s.state.Join = TunnelState{Phase: PhaseStarting, Message: "connecting; host approval may be required"}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartJoin(ctx, joinArg, func(line string) { s.handleJoinLine(id, plan, line) })
	if err != nil {
		s.finishJoin(id, ctx.Err() != nil, fmt.Errorf("couldn't start potato: %w", err))
		cancel()
		return err
	}
	go func() {
		err := proc.Wait()
		s.finishJoin(id, ctx.Err() != nil, err)
		cancel()
	}()
	return nil
}

// finishJoin records the end of run id; see finishHost.
func (s *PotatoService) finishJoin(id int64, stopped bool, err error) {
	s.mu.Lock()
	if s.joinID != id {
		s.mu.Unlock()
		return
	}
	s.joinID = 0
	s.joinCancel = nil
	close(s.joinDone)
	if err != nil && !stopped {
		s.state.Join = TunnelState{Phase: PhaseError, Message: exitMessage(s.joinLast, err)}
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
	_, err := planInvite(inviteText)
	s.update(func(state *UIState) {
		if state.Join.Phase != PhaseIdle && state.Join.Phase != PhaseError {
			// A join is running. Leave it, and what the screen says about
			// it, alone: a clicked link must not disturb a live session.
			return
		}
		state.Invite = inviteText
		state.InviteFromLink = true
		if err != nil {
			state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
		} else {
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
	s.update(func(state *UIState) {
		state.Theme = theme
		if s.deps.Settings != nil {
			state.SettingsWarning = ""
		}
	})
	return nil
}

// describeHolder names whoever else opens potato:// links now, for the
// window to show before Enable takes the links over. It is empty when
// nothing is registered or this program holds them.
func describeHolder(command string, mine bool) string {
	switch {
	case mine || command == "":
		return ""
	case protocol.IsCLICommand(command):
		return "the potato console (set up by potato install)"
	case protocol.IsCompanionCommand(command):
		return "another copy of this window: " + command
	default:
		return "another program: " + command
	}
}

// refreshRegistration re-reads who holds potato:// links, so the window
// shows the registry's answer and not what the last click intended.
func (s *PotatoService) refreshRegistration() {
	command, mine, err := s.deps.Registrar.Holder()
	s.update(func(state *UIState) {
		state.RegistrationWarning = ""
		if err != nil {
			// Don't keep asserting what could no longer be read.
			state.RegistrationWarning = err.Error()
			state.ProtocolRegistered = false
			state.ProtocolHolder = ""
			return
		}
		state.ProtocolRegistered = mine
		state.ProtocolHolder = describeHolder(command, mine)
	})
}

// RegisterProtocol enables potato:// links for the current user.
func (s *PotatoService) RegisterProtocol() error {
	if s.deps.Registrar == nil {
		return protocol.ErrUnsupported
	}
	err := s.deps.Registrar.Register()
	s.refreshRegistration()
	return err
}

// UnregisterProtocol stops potato:// links opening this program. If another
// program has taken the links over since, its handler stays and the error
// says so.
func (s *PotatoService) UnregisterProtocol() error {
	if s.deps.Registrar == nil {
		return protocol.ErrUnsupported
	}
	err := s.deps.Registrar.Unregister()
	s.refreshRegistration()
	return err
}

// CopyText copies text through the platform clipboard.
func (s *PotatoService) CopyText(text string) bool {
	return s.deps.Clipboard != nil && s.deps.Clipboard.SetText(text)
}

// ServiceShutdown stops the child processes when Wails shuts down, and waits
// for them to end: the companion exiting first would leave a potato process
// sharing or forwarding with no window to stop it.
func (s *PotatoService) ServiceShutdown() error {
	s.StopHost()
	s.StopJoin()
	s.mu.Lock()
	waits := []chan struct{}{}
	if s.hostCancel != nil {
		waits = append(waits, s.hostDone)
	}
	if s.joinCancel != nil {
		waits = append(waits, s.joinDone)
	}
	s.mu.Unlock()
	deadline := time.After(shutdownWait)
	for _, done := range waits {
		select {
		case <-done:
		case <-deadline:
			return errors.New("potato was still running when the window closed")
		}
	}
	return nil
}
