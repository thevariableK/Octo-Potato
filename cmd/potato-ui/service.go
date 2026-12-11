package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/protocol"
	"github.com/thevariableK/Octo-Potato/internal/settings"
	"github.com/thevariableK/Octo-Potato/internal/stream"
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
	Phase string `json:"phase"`
	// Run is the session token of the run this describes, fresh for every
	// process the window starts: the one going, or in the error phase the
	// one that failed; 0 when idle. Stop and the host's commands carry it
	// back, so a click meant for a run that has ended can't act on the
	// next one.
	Run     int64  `json:"run,omitempty"`
	Message string `json:"message,omitempty"`
	Invite  string `json:"invite,omitempty"`
	// AccessLabel, Access and AccessHelp say what a joined friend uses
	// once forwarding works, from the same plan `potato join` follows: the
	// SPT launcher address, a browser address, or plain addresses.
	AccessLabel string `json:"accessLabel,omitempty"`
	Access      string `json:"access,omitempty"`
	AccessHelp  string `json:"accessHelp,omitempty"`
	// LaunchApp, for a join forwarding an invite whose game potato can
	// start, is the game's name; Launch is what became of it: started,
	// exited or failed (stream.Launch), "" before.
	LaunchApp string `json:"launchApp,omitempty"`
	Launch    string `json:"launch,omitempty"`
	// Quality, for a join that forwards, is its latest quality report
	// (stream.Quality) in words; QualityWarn says it dropped packets or
	// couldn't open a tunnel flow.
	Quality     string `json:"quality,omitempty"`
	QualityWarn bool   `json:"qualityWarn,omitempty"`
	// SelfTest says this run is an ephemeral connection test. For a host,
	// TCP/UDP/Target carry the ephemeral test ports; for a join, TestResult,
	// TestWarn, and TestMetrics hold the latest automated probe summary.
	SelfTest    bool             `json:"selfTest,omitempty"`
	TCP         string           `json:"tcp,omitempty"`
	UDP         string           `json:"udp,omitempty"`
	Target      string           `json:"target,omitempty"`
	Path        string           `json:"path,omitempty"`
	LatencyMs   int64            `json:"latencyMs,omitempty"`
	TestResult  string           `json:"testResult,omitempty"`
	TestWarn    bool             `json:"testWarn,omitempty"`
	TestMetrics *SelfTestMetrics `json:"testMetrics,omitempty"`
}

// SelfTestMetrics holds structured TCP/UDP measurements from stream.TestResult
// so the companion UI can render metric chips without parsing summary text.
type SelfTestMetrics struct {
	TCPOK       bool  `json:"tcpOk"`
	TCPMs       int64 `json:"tcpMs"`
	UDPSent     int   `json:"udpSent"`
	UDPReceived int   `json:"udpReceived"`
	UDPBigOK    bool  `json:"udpBigOk"`
	UDPAvgMs    int64 `json:"udpAvgMs"`
	UDPJitterMs int64 `json:"udpJitterMs"`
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
	Theme              string        `json:"theme"`
	Themes             []ThemeOption `json:"themes"`
	ProtocolRegistered bool          `json:"protocolRegistered"`
	ProtocolHolder     string        `json:"protocolHolder,omitempty"`
	ProtocolSupported  bool          `json:"protocolSupported"`
	Invite             string        `json:"invite"`
	InviteFromLink     bool          `json:"inviteFromLink"`
	Host               TunnelState   `json:"host"`
	// HostShare is the saved share Start Hosting starts; "" is the
	// default identity.
	HostShare string `json:"hostShare"`
	// Creating is the new share a run is creating, until it goes online
	// or ends: the selection changes only once it exists.
	Creating string `json:"creating,omitempty"`
	// HostRefusal is why potato last refused to start hosting, until the
	// next start or Dismiss.
	HostRefusal *HostRefusal `json:"hostRefusal,omitempty"`
	// Shares are the saved shares, the default identity first;
	// SharesError says why they couldn't be read, and SharesNote warns of
	// an unfinished adoption. Apps are what a new share can serve.
	Shares      []ShareRow `json:"shares"`
	SharesError string     `json:"sharesError,omitempty"`
	// SharesMessage reports the last change to the shares.
	SharesMessage string `json:"sharesMessage,omitempty"`
	// AdoptionPending says the shares panel can finish an interrupted
	// move of the default identity. SharesBusy says a share is being
	// removed or moved: nothing starts until it is done.
	AdoptionPending bool `json:"adoptionPending"`
	// DefaultUnset says the default identity has never shared anything:
	// Start hosting then asks what to share instead of starting it.
	DefaultUnset bool `json:"defaultUnset"`
	// LaunchBusy says a game launch or program choice is under way, and
	// LaunchError why the last one failed. It may name files: the Join
	// screen shows it, the log doesn't.
	LaunchBusy  bool   `json:"launchBusy"`
	LaunchError string `json:"launchError,omitempty"`
	// TestBusy says a connection-test probe is running on Join, and
	// TestError why the last one failed to start or finish.
	TestBusy  bool   `json:"testBusy"`
	TestError string `json:"testError,omitempty"`
	// LauncherServers counts potato's servers in the SPT launcher beside
	// potato.exe, which the Join screen offers to remove; 0 hides the
	// offer. LauncherBusy says they are being removed, LauncherMessage
	// how that went, and LauncherError why it failed, which may name
	// files: the Join screen shows it, the log doesn't.
	LauncherServers int         `json:"launcherServers"`
	LauncherBusy    bool        `json:"launcherBusy"`
	LauncherMessage string      `json:"launcherMessage,omitempty"`
	LauncherError   string      `json:"launcherError,omitempty"`
	SharesBusy      bool        `json:"sharesBusy"`
	SharesNote      string      `json:"sharesNote,omitempty"`
	Apps            []AppOption `json:"apps"`
	Join            TunnelState `json:"join"`
	// JoinRefusal, when set, is why potato refused the last join, until
	// the next join, a clicked link, an invite that can't be joined, or
	// Dismiss.
	JoinRefusal    *JoinRefusal `json:"joinRefusal,omitempty"`
	PendingFriends []string     `json:"pendingFriends"`
	// Friends is the running host's guest list, from potato's latest
	// snapshot, without pending requests: allowed and blocked friends,
	// and those -open let in for this run.
	Friends             []FriendRow `json:"friends"`
	SettingsWarning     string      `json:"settingsWarning,omitempty"`
	RegistrationWarning string      `json:"registrationWarning,omitempty"`
	// Seq numbers the states in the order they were taken. They are sent
	// after the lock is released, so one can overtake another: readers
	// drop a state older than one they have.
	Seq int64 `json:"seq"`
	// InviteSeq counts clicked links, so a link clicked again replaces
	// the box even when its text is the same.
	InviteSeq int64 `json:"inviteSeq"`
}

// FriendRow is a friend in the running host's guest list: their ID, the
// name the host gave them, and their status (stream.GuestAllowed,
// GuestBlocked or GuestOpen).
type FriendRow struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status"`
	// Path, for a friend active lately, is how the host reaches them
	// (stream.PathDirect or PathRelayed), and RxBytes and TxBytes what it
	// carried since the host first saw them this run (stream.Peers).
	Path    string `json:"path,omitempty"`
	RxBytes int64  `json:"rxBytes,omitempty"`
	TxBytes int64  `json:"txBytes,omitempty"`
}

// LogEntry is a process output line forwarded to the frontend.
type LogEntry struct {
	Scope string `json:"scope"`
	// Run is the session token of the run that logged it; 0 for the
	// window's own lines.
	Run     int64  `json:"run,omitempty"`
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
	Shares    ShareStore
	Settings  SettingsStore
	Registrar Registrar
	Clipboard Clipboard
	// Launches and Picker start games for joins; without them the Join
	// screen doesn't offer to.
	Launches LaunchStore
	Picker   ProgramPicker
	// Reports asks where to save a field-test report.
	Reports ReportSaver
	// Launcher finds and removes potato's servers in the SPT launcher;
	// without it the Join screen doesn't offer to.
	Launcher LauncherCleaner
	// Notifier tells the user, outside the window, that friends ask to
	// join; without it they see so only in the window.
	Notifier  Notifier
	EmitState func(UIState)
	EmitLog   func(LogEntry)
}

// PotatoService is the bound backend service for the desktop UI.
type PotatoService struct {
	deps Dependencies

	// refreshMu runs one share listing at a time; refreshQueued says one
	// is waiting for it, and closing that the window is closing.
	refreshMu sync.Mutex
	// settingsMu runs one settings save at a time, from reading what to
	// save to recording what was saved.
	settingsMu    sync.Mutex
	refreshQueued atomic.Bool
	closing       atomic.Bool

	mu    sync.Mutex
	state UIState
	seq   int64 // the last UIState.Seq
	// shutDown is set, under mu, once the window is closing: nothing new
	// starts after the running processes were stopped.
	shutDown   bool
	nextID     int64
	hostID     int64
	joinID     int64
	hostCancel context.CancelFunc
	joinCancel context.CancelFunc
	hostProc   HostProcess
	// hostDone and joinDone are closed when that run has fully ended.
	hostDone chan struct{}
	joinDone chan struct{}
	// hostLast and joinLast hold the run's latest log line, the CLI's own
	// explanation when it exits with an error and no stopped event.
	hostLast string
	joinLast string
	// hostErr and joinErr are the stopped event's error message, if any:
	// why the run ended, for the window to show.
	hostErr string
	joinErr string
	// hostEnded and joinEnded say the run's stopped event arrived.
	hostEnded bool
	joinEnded bool
	// hostDown holds the shared ports nothing answers on yet, as the CLI
	// reported them, by address.
	hostDown map[string]string
	// hostPeers is the host's latest peers report, by friend ID.
	hostPeers map[string]stream.PeerTraffic
	// hostAsked holds the friends whose request this run has announced,
	// and hostNotifyFailed says announcing failed once already.
	hostAsked        map[string]bool
	hostNotifyFailed bool
	// noticeMu guards notice, the latest announcement not yet shown, and
	// noticeBusy, that a goroutine is showing them.
	noticeMu   sync.Mutex
	notice     *waitingNotice
	noticeBusy bool
	// launcherMu runs one look at the SPT launcher at a time.
	launcherMu sync.Mutex
	// joinPath is what the join's latest direct or relayed report says,
	// for when forwarding starts, and joinPathKind its normalized path ("direct"/"relayed").
	joinPath     string
	joinPathKind string
	// joinStopErr is the join run's stopped error; joinPlan and
	// joinRunInvite are the plan and invite text it started with.
	joinStopErr   *stream.Error
	joinPlan      joinplan.Plan
	joinRunInvite string
	// joinProc is the join run's process, joinCommands numbers its
	// commands and joinAcks holds where each waiting one wants its ack,
	// as for the host. joinGame is the latest launch state of its game,
	// and launchRun the join run a launch or program choice is for.
	joinProc     Process
	joinCommands int64
	joinAcks     map[string]chan *stream.Ack
	joinGame     string
	launchRun    int64
	testRun      int64
	// reportLog is the latest log lines, for a field-test report; reportMu
	// guards it.
	reportMu  sync.Mutex
	reportLog []reportLine
	// hostCommands numbers the host run's commands, and hostAcks holds,
	// by ID, where each command still waiting wants its ack.
	hostCommands int64
	hostAcks     map[string]chan *stream.Ack
	// hostStopErr is the host run's stopped error, and hostRunShare and
	// hostRunNew the share it started and the service it passed;
	// hostRunCreate says it was creating that share.
	hostStopErr     *stream.Error
	hostRunShare    string
	hostRunNew      HostOptions
	hostRunCreate   bool
	hostRunSelfTest bool
	// hostNew is the service (HostOptions.service) Start hosting passes
	// with HostShare: set for a share this window created, until potato
	// has recorded it (a create run that ended early may have saved only
	// its identity).
	hostNew HostOptions
	// selectCreated is a share a create run made, perhaps, before it
	// ended without going online: the next listing selects it if it's
	// there, with selectNew as hostNew.
	selectCreated string
	selectNew     HostOptions
	// savedShare is the host share settings.json holds.
	savedShare string
	// pendingAdoption is the share an interrupted adoption moves into.
	pendingAdoption string
	// keepDigest confirms the audience change HostRefusal shows, for that
	// share; "" when it shows none.
	keepDigest string
	keepShare  string
	keepNew    HostOptions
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

// inviteLinkPattern finds an invite link in pasted text, and in log lines
// as a safeguard: the CLI keeps the invite out of its log already.
var inviteLinkPattern = regexp.MustCompile(`(?i)potato://join/\S+`)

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
		Friends:           []FriendRow{},
		Shares:            []ShareRow{},
		Apps:              appOptions(),
	}
	if deps.Settings != nil {
		loaded, err := deps.Settings.Load()
		s.state.Theme = loaded.Theme
		if shareNamePattern.MatchString(loaded.HostShare) {
			s.state.HostShare, s.savedShare = loaded.HostShare, loaded.HostShare
		}
		if err != nil {
			s.state.SettingsWarning = hideHomes(err.Error())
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
	s.seq++
	out := s.state
	out.Seq = s.seq
	// What the window shows can name files: hide whose they are.
	for _, f := range []*string{&out.ProtocolHolder, &out.SharesError, &out.LaunchError, &out.LauncherError,
		&out.Host.Message, &out.Join.Message, &out.SettingsWarning, &out.RegistrationWarning} {
		*f = hideHomes(*f)
	}
	out.Themes = append([]ThemeOption(nil), s.state.Themes...)
	out.PendingFriends = append([]string(nil), s.state.PendingFriends...)
	out.Friends = append([]FriendRow(nil), s.state.Friends...)
	if s.state.Join.TestMetrics != nil {
		tm := *s.state.Join.TestMetrics
		out.Join.TestMetrics = &tm
	}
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

func (s *PotatoService) emitLog(scope string, run int64, message string) {
	message = hideHomes(message)
	s.remember(scope, run, message)
	if s.deps.EmitLog != nil {
		s.deps.EmitLog(LogEntry{Scope: scope, Run: run, Message: message})
	}
}

func cleanInviteLink(s string) string {
	return strings.TrimRight(s, ".,;)]}\"'")
}

// redactInvites hides invite links and bare tailcat addresses in a line
// bound for the visible log. An invite is a bearer secret, and the log is
// the part of the window most likely to end up in a screenshot.
func redactInvites(line string) string {
	line = inviteLinkPattern.ReplaceAllString(line, "potato://join/[hidden]")
	return tailcatAddrPattern.ReplaceAllString(line, "tc[hidden]")
}

// exitMessage explains a failed run. The stopped event's error says why;
// failing that, a stream this window couldn't use (potato's later log
// lines are about being stopped for it); then the CLI's last log line,
// since the exit status alone ("exit status 1") says little. A run that
// ended with none of these ended unexpectedly, as far as this window can
// tell.
func exitMessage(stopped, last string, err error) string {
	var broken *brokenStream
	switch {
	case stopped != "":
		return stopped
	case errors.As(err, &broken):
		return broken.Error()
	case strings.TrimSpace(last) != "" && err != nil:
		return strings.TrimSpace(last)
	case err != nil:
		return err.Error()
	}
	return "potato ended without saying why"
}

// failed reports whether a run that ended unasked failed: it exited with
// an error, its stopped event carried one, or it never sent stopped.
func failed(stopped bool, err error, stoppedErr string, ended bool) bool {
	return !stopped && (err != nil || stoppedErr != "" || !ended)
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
	s.emitLog("host", id, shown)
	s.mu.Lock()
	if s.hostID == id && strings.TrimSpace(shown) != "" {
		s.hostLast = shown
	}
	s.mu.Unlock()
}

// hostMessage is what the host row says while it runs: the first shared
// port nothing answers on, if any, else that the tunnel is up.
func (s *PotatoService) hostMessageLocked() string {
	for _, addr := range sortedKeys(s.hostDown) {
		return fmt.Sprintf("nothing answers on %s yet (%s); friends can't use it until your server is running there", addr, s.hostDown[addr])
	}
	if s.hostRunSelfTest {
		return "connection test ready — send the invite to a friend"
	}
	return "tunnel ready"
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// handleHostEvent follows run id's event stream.
func (s *PotatoService) handleHostEvent(id int64, ev any) {
	s.mu.Lock()
	if s.hostID != id {
		s.mu.Unlock()
		return
	}
	switch e := ev.(type) {
	case *stream.Hosting:
		if s.hostRunSelfTest {
			if s.state.Host.Phase == PhaseStarting {
				tcp, udp := endpointPorts(e.Ports)
				s.state.Host = TunnelState{
					Phase:    PhaseReady,
					Run:      id,
					SelfTest: true,
					Message:  s.hostMessageLocked(),
					Invite:   e.Invite,
					TCP:      tcp,
					UDP:      udp,
					Target:   e.Target,
				}
			}
			break
		}
		// Only select a newly requested identity once the CLI actually owns it.
		s.state.HostShare, s.hostNew = s.hostRunShare, s.hostRunNew
		s.state.Creating = ""
		if s.state.Host.Phase == PhaseStarting {
			s.state.Host = TunnelState{Phase: PhaseReady, Run: id, Message: s.hostMessageLocked(), Invite: e.Invite}
		}
		// The share now shows as running, and a new one is listed. One
		// that went online is the one to host next time too.
		s.refreshSharesLater()
		go s.saveSettings()
	case *stream.Guests:
		// A whole new list: requests answered elsewhere (or typed in the
		// console) lose their row, and ones the CLI didn't announce get one.
		pending, friends := []string{}, []FriendRow{}
		for _, g := range e.Guests {
			switch g.Status {
			case stream.GuestPending:
				pending = append(pending, g.ID)
			case stream.GuestAllowed, stream.GuestBlocked, stream.GuestOpen:
				friends = append(friends, FriendRow{ID: g.ID, Name: g.Name, Status: g.Status})
			}
		}
		s.state.PendingFriends, s.state.Friends = pending, friends
		s.mergePeersLocked()
		if s.newRequestsLocked(pending) {
			waiting := len(pending)
			state := s.snapshotLocked()
			s.mu.Unlock()
			s.emit(state)
			s.queueNotice(id, waiting)
			return
		}
	case *stream.Peers:
		s.hostPeers = map[string]stream.PeerTraffic{}
		for _, p := range e.Peers {
			s.hostPeers[p.ID] = p
		}
		s.mergePeersLocked()
	case *stream.Port:
		if e.Accepting {
			delete(s.hostDown, e.Address)
		} else {
			s.hostDown[e.Address] = e.Problem
		}
		if s.state.Host.Phase == PhaseReady {
			s.state.Host.Message = s.hostMessageLocked()
		}
	case *stream.Ack:
		if ch := s.hostAcks[e.ID]; ch != nil {
			delete(s.hostAcks, e.ID)
			ch <- e
		}
		s.mu.Unlock()
		return
	case *stream.Stopped:
		s.hostEnded = true
		if e.Error != nil {
			s.hostErr = e.Error.Message
			s.hostStopErr = e.Error
		}
	default:
		s.mu.Unlock()
		return
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// StartHost starts hosting through the current potato CLI: the share this
// window hosts, the default identity until one is chosen.
func (s *PotatoService) StartHost() error {
	return s.startHost(HostOptions{}, true)
}

// errClosing refuses to start anything once the window is closing.
var errClosing = errors.New("the window is closing")

// errChooseFirst is Start hosting with nothing chosen to share.
var errChooseFirst = errors.New("choose what to share first: create a share for an app or your own ports")

// KeepAccessAndStart starts hosting again, confirming exactly the audience
// change the refusal showed. If anything in it changed meanwhile, potato
// refuses again and shows the new change.
func (s *PotatoService) KeepAccessAndStart() error {
	s.mu.Lock()
	opts := s.keepNew
	opts.Share, opts.KeepGuests = s.keepShare, s.keepDigest
	s.mu.Unlock()
	if opts.KeepGuests == "" {
		return errors.New("there's no audience change to confirm")
	}
	return s.startHost(opts, false)
}

// StartAdoptedShare starts the saved share the default identity moved to,
// as the refusal offered, and hosts that share from now on.
func (s *PotatoService) StartAdoptedShare() error {
	s.mu.Lock()
	r := s.state.HostRefusal
	s.mu.Unlock()
	if r == nil || r.StartShare == "" {
		return errors.New("there's no saved share to start")
	}
	return s.startHost(HostOptions{Share: r.StartShare}, false)
}

// DismissRefusal clears the refusal: Cancel changes nothing else.
func (s *PotatoService) DismissRefusal() {
	s.mu.Lock()
	s.state.HostRefusal = nil
	s.keepDigest, s.keepShare, s.keepNew = "", "", HostOptions{}
	if s.state.Host.Phase == PhaseError {
		s.state.Host = TunnelState{Phase: PhaseIdle}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
}

// startHost starts hosting with opts or, if selected, with the share
// selected when it takes the lock: one picked meanwhile is the one started.
func (s *PotatoService) startHost(opts HostOptions, selected bool) error {
	if s.deps.Runner == nil {
		return errors.New("potato CLI runner is unavailable")
	}
	s.mu.Lock()
	if s.shutDown {
		s.mu.Unlock()
		return errClosing
	}
	if selected {
		opts = s.hostNew
		opts.Share = s.state.HostShare
		if opts == (HostOptions{}) && s.state.DefaultUnset {
			// potato would refuse: nothing says what to share.
			s.mu.Unlock()
			return errChooseFirst
		}
	}
	if s.hostCancel != nil {
		s.mu.Unlock()
		return errors.New("hosting is already running")
	}
	if s.state.SharesBusy {
		s.mu.Unlock()
		return errors.New("wait for the share change to finish")
	}
	s.state.Creating = ""
	if opts.SelfTest {
		s.hostRunShare, s.hostRunNew, s.hostRunCreate = "", HostOptions{}, false
	} else {
		if opts.CreateOnly {
			s.state.Creating = opts.Share
		} else {
			s.state.HostShare, s.hostNew = opts.Share, opts.service()
		}
		s.selectCreated, s.selectNew = "", HostOptions{}
		s.hostRunShare, s.hostRunNew, s.hostRunCreate = opts.Share, opts.service(), opts.CreateOnly
	}
	s.hostRunSelfTest = opts.SelfTest
	s.state.HostRefusal = nil
	s.keepDigest, s.keepShare, s.keepNew = "", "", HostOptions{}
	s.hostStopErr = nil
	s.nextID++
	id := s.nextID
	ctx, cancel := context.WithCancel(context.Background())
	s.hostCancel = cancel
	s.hostID = id
	s.hostDone = make(chan struct{})
	s.hostLast, s.hostErr, s.hostEnded, s.hostDown = "", "", false, map[string]string{}
	s.hostPeers = map[string]stream.PeerTraffic{}
	s.hostAsked, s.hostNotifyFailed = map[string]bool{}, false
	s.hostCommands, s.hostAcks = 0, map[string]chan *stream.Ack{}
	hostMsg := "starting potato host"
	if opts.SelfTest {
		hostMsg = "starting connection test"
	}
	s.state.Host = TunnelState{Phase: PhaseStarting, Run: id, SelfTest: opts.SelfTest, Message: hostMsg}
	s.state.PendingFriends, s.state.Friends = []string{}, []FriendRow{}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartHost(ctx, opts, Output{
		Line:  func(line string) { s.handleHostLine(id, line) },
		Event: func(ev any) { s.handleHostEvent(id, ev) },
	})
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
	s.hostRunSelfTest = false
	close(s.hostDone)
	s.state.PendingFriends, s.state.Friends = []string{}, []FriendRow{}
	// A create run that never went online may still have saved the share
	// (potato saves it before connecting), unless potato refused because
	// the name was taken: then the share is someone else's.
	if s.state.Creating != "" && !nameTaken(s.hostStopErr) {
		s.selectCreated, s.selectNew = s.hostRunShare, s.hostRunNew
	}
	s.state.Creating = ""
	if failed(stopped, err, s.hostErr, s.hostEnded) {
		// A coded error before the share went online is a refusal to
		// start; one after it is just why the run ended.
		refused := s.state.Host.Phase == PhaseStarting
		s.state.Host = TunnelState{Phase: PhaseError, Run: id, Message: exitMessage(s.hostErr, s.hostLast, err)}
		if e := s.hostStopErr; refused && e != nil && e.Code != "" {
			var keep string
			if s.hostRunCreate && nameTaken(e) {
				s.state.HostRefusal = describeNameTaken(e, s.hostRunShare)
			} else {
				s.state.HostRefusal, keep = describeRefusal(e)
			}
			if keep != "" {
				s.keepDigest, s.keepShare, s.keepNew = keep, s.hostRunShare, s.hostRunNew
			}
		}
	} else {
		s.state.Host = TunnelState{Phase: PhaseIdle}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	// After a connection test too: a share created just before it may
	// still be waiting for a listing to select it.
	s.refreshSharesLater()
}

// StopHost stops host run run, the one the window showed when Stop was
// pressed. A click meant for a run that has ended doesn't stop the next.
// Either way the window gets the current state back, so it shows which
// run is going.
func (s *PotatoService) StopHost(run int64) { s.stopHost(run, false) }

// stopHost stops host run run, or with anyRun whichever is going.
func (s *PotatoService) stopHost(run int64, anyRun bool) {
	s.mu.Lock()
	if s.hostCancel != nil && (anyRun || run == s.hostID) {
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

// commandWait bounds how long a host command waits for potato's answer. A
// variable for tests.
var commandWait = 30 * time.Second

// sendHostCommand runs one console command in the host CLI and returns
// what it did: nil if it worked (its reply is in the host log), else why
// not. The write and the wait happen outside the lock: the CLI may not be
// reading yet, and that must not freeze Stop or the rest of the window.
//
// The CLI answers each command with an ack, after the guest list the
// command changed, so the approval rows are current when this returns.
// It answers every command it read before stopping; this run ending
// first means potato stopped before reading it.
//
// run is the host run the command is for: a command for one that has
// ended isn't sent to the next, which may be another share with other
// friends.
func (s *PotatoService) sendHostCommand(run int64, command string) error {
	if len(command) > maxHostCommand {
		return fmt.Errorf("host command is too long (over %d bytes)", maxHostCommand)
	}
	s.mu.Lock()
	proc, done, acks := s.hostProc, s.hostDone, s.hostAcks
	if proc == nil {
		s.mu.Unlock()
		return errors.New("hosting is not running")
	}
	if run == 0 {
		s.mu.Unlock()
		return errors.New("the window doesn't show a host session yet, so the command wasn't sent")
	}
	if run != s.hostID {
		s.mu.Unlock()
		return errors.New("hosting restarted since, so the command wasn't sent: check it against the new run")
	}
	s.hostCommands++
	id := strconv.FormatInt(s.hostCommands, 10)
	answer := make(chan *stream.Ack, 1)
	acks[id] = answer
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(acks, id)
		s.mu.Unlock()
	}()

	if err := proc.Send(stream.Command{ID: id, Line: command}); err != nil {
		return err
	}
	var ack *stream.Ack
	select {
	case ack = <-answer:
	case <-done:
		select {
		case ack = <-answer:
		default:
			return errors.New("potato stopped before running the command")
		}
	case <-time.After(commandWait):
		return fmt.Errorf("potato didn't answer the command within %v; it may still run it", commandWait)
	}
	if ack.Error != nil {
		return errors.New(ack.Error.Message)
	}
	for _, line := range strings.Split(ack.Message, "\n") {
		if strings.TrimSpace(line) != "" {
			s.emitLog("host", run, line)
		}
	}
	if ack.Warning != "" {
		s.emitLog("host", run, "warning: "+ack.Warning)
	}
	return nil
}

// SendHostCommand runs one command in the host CLI's approval console. A
// typed allow, deny or kick answers a pending request like the buttons do:
// the guest list the CLI sends with its answer replaces the rows.
func (s *PotatoService) SendHostCommand(run int64, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("host command is empty")
	}
	if strings.ContainsAny(command, "\r\n") {
		return errors.New("host command must be one line")
	}
	return s.sendHostCommand(run, command)
}

// answerFriend runs verb on friend id in host run run, with any further
// words (a new name).
func (s *PotatoService) answerFriend(run int64, id, verb string, more ...string) error {
	id = strings.TrimSpace(id)
	if !friendIDPattern.MatchString(id) || strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("invalid friend ID %q", id)
	}
	return s.sendHostCommand(run, strings.Join(append([]string{verb, id}, more...), " "))
}

// ApproveFriend approves a pending friend of host run run through the
// host CLI.
func (s *PotatoService) ApproveFriend(run int64, id string) error {
	return s.answerFriend(run, id, "allow")
}

// DenyFriend denies a pending friend of host run run through the host CLI.
func (s *PotatoService) DenyFriend(run int64, id string) error {
	return s.answerFriend(run, id, "deny")
}

// KickFriend disconnects a friend of host run run and blocks them; Allow
// (ApproveFriend) undoes it.
func (s *PotatoService) KickFriend(run int64, id string) error {
	return s.answerFriend(run, id, "kick")
}

// friendIDPattern is a friend ID as potato's guest lists give it, or a
// prefix of one: hex only, so it can't carry a second word.
var friendIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{1,64}$`)

// maxFriendName bounds the name a host gives a friend, in characters.
const maxFriendName = 40

// RenameFriend gives an allowed friend of host run run a name, which
// potato keeps with their approval.
func (s *PotatoService) RenameFriend(run int64, id, name string) error {
	name = strings.Join(strings.Fields(name), " ")
	switch {
	case name == "":
		return errors.New("type a name")
	case utf8.RuneCountInString(name) > maxFriendName:
		return fmt.Errorf("a name has at most %d characters", maxFriendName)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return errors.New("a name can't hold control characters")
	case friendIDPattern.MatchString(name):
		// potato's rule: IDs and names are looked up alike.
		return fmt.Errorf("%q looks like an ID: pick a name with a letter outside a to f", name)
	}
	s.mu.Lock()
	allowed := slices.ContainsFunc(s.state.Friends, func(f FriendRow) bool {
		return f.ID == id && f.Status == stream.GuestAllowed
	})
	s.mu.Unlock()
	if !allowed {
		// potato refuses too; this says so before asking.
		return errors.New("only an allowed friend can be renamed")
	}
	// name finds the friend by ID only and renames only an allowed one,
	// so a friend kicked meanwhile isn't let back in, unlike with allow.
	return s.answerFriend(run, id, "name", name)
}

func (s *PotatoService) handleJoinLine(id int64, line string) {
	shown := redactInvites(line)
	s.emitLog("join", id, shown)
	s.mu.Lock()
	if s.joinID == id && strings.TrimSpace(shown) != "" {
		s.joinLast = shown
	}
	s.mu.Unlock()
}

// connectionMessage says how a join's tunnel is doing.
func connectionMessage(c *stream.Connection) string {
	switch c.State {
	case stream.StateLost:
		return "connection lost: the host is offline, restarted, or removed you. Retrying until they're back"
	case stream.StateDirect:
		return "forwarding (direct connection)"
	case stream.StateRelayed:
		return "forwarding (relayed; looking for a direct path)"
	case stream.StateConnecting:
		return "reconnected; your game should recover on its own"
	}
	return "forwarding"
}

// launcherHelp says what to do in the SPT launcher, given what potato did
// with it.
func launcherHelp(e *stream.Launcher) string {
	const play = " Open the launcher, pick it, log in, and play."
	switch e.State {
	case stream.LauncherAdded:
		return fmt.Sprintf("potato added this server to your SPT launcher as %q.", e.Name) + play
	case stream.LauncherUpdated:
		return fmt.Sprintf("potato pointed %q in your SPT launcher at this address.", e.Name) + play
	case stream.LauncherPresent:
		return fmt.Sprintf("This server is in your SPT launcher already, as %q.", e.Name) + play
	case stream.LauncherWaiting:
		return "Your SPT launcher is open, so potato can't add this server yet: close the launcher and potato adds it, then open it again. Or add this address in the launcher yourself."
	}
	switch e.Reason {
	case stream.LauncherNotFound:
		return "potato didn't find SPT beside potato.exe, so add this address in the SPT launcher yourself. With potato.exe in your SPT folder, potato adds it for you."
	case stream.LauncherError:
		return "potato couldn't add this server to your SPT launcher (the signal log says why): add this address there yourself."
	}
	return "Add this address in the SPT launcher yourself."
}

// handleJoinEvent follows run id's event stream. plan is what the invite
// asks for, from which the window says how to use the forwarded ports.
func (s *PotatoService) handleJoinEvent(id int64, plan joinplan.Plan, ev any) {
	s.mu.Lock()
	if s.joinID != id {
		s.mu.Unlock()
		return
	}
	j := &s.state.Join
	switch e := ev.(type) {
	case *stream.Joining:
		if j.Phase == PhaseStarting {
			j.Message = fmt.Sprintf("connecting (your ID is %s)", e.ID)
		}
	case *stream.Waiting:
		if j.Phase == PhaseStarting {
			j.Message = fmt.Sprintf("waiting for the host. If they haven't let you in yet, tell them your ID: %s", e.ID)
		}
	case *stream.Connection:
		switch {
		case j.Phase == PhaseStarting && e.State == stream.StateConnected:
			j.Message = "connected; opening the local ports"
		case j.Phase == PhaseStarting && e.State == stream.StateLost:
			j.Message = connectionMessage(e)
		case j.Phase == PhaseStarting && (e.State == stream.StateDirect || e.State == stream.StateRelayed):
			// The path can be known before the ports are: keep it for
			// the forwarding message.
			s.joinPath = connectionMessage(e)
			if e.State == stream.StateDirect {
				s.joinPathKind = stream.PathDirect
			} else {
				s.joinPathKind = stream.PathRelayed
			}
		case j.Phase == PhaseReady:
			j.Message = connectionMessage(e)
			switch e.State {
			case stream.StateDirect:
				j.Path = stream.PathDirect
			case stream.StateRelayed:
				j.Path = stream.PathRelayed
			case stream.StateLost, stream.StateConnecting:
				// The last report is about a link that's gone; the
				// next says how the new one does.
				j.Quality, j.QualityWarn, j.Path, j.LatencyMs = "", false, "", 0
				j.TestResult, j.TestWarn, j.TestMetrics = "", false, nil
			}
		}
	case *stream.Quality:
		if j.Phase == PhaseReady {
			j.Quality, j.QualityWarn = qualitySummary(e)
			switch e.State {
			case stream.StateDirect:
				j.Path = stream.PathDirect
			case stream.StateRelayed:
				j.Path = stream.PathRelayed
			}
			j.LatencyMs = e.LatencyMs
		}
	case *stream.Launch:
		s.joinGame = e.State
		if j.Phase == PhaseReady {
			j.Launch = e.State
		}
	case *stream.Ack:
		if ch := s.joinAcks[e.ID]; ch != nil {
			delete(s.joinAcks, e.ID)
			ch <- e
		}
		s.mu.Unlock()
		return
	case *stream.Launcher:
		// What potato did with the SPT launcher replaces the directions'
		// "if potato added it" guess.
		if j.Phase == PhaseReady {
			j.AccessHelp = launcherHelp(e)
		}
	case *stream.TestResult:
		if j.Phase == PhaseReady {
			j.TestResult = e.Summary
			j.TestWarn = !e.OK
			j.TestMetrics = &SelfTestMetrics{
				TCPOK:       e.TCPOK,
				TCPMs:       e.TCPMs,
				UDPSent:     e.UDPSent,
				UDPReceived: e.UDPReceived,
				UDPBigOK:    e.UDPBigOK,
				UDPAvgMs:    e.UDPAvgMs,
				UDPJitterMs: e.UDPJitterMs,
			}
		}
	case *stream.Forwarding:
		if j.Phase == PhaseStarting {
			a := plan.Access(joinBind)
			*j = TunnelState{Phase: PhaseReady, Run: id, SelfTest: plan.IsSelfTest(), Path: s.joinPathKind, Message: cmp.Or(s.joinPath, "forwarding"), AccessLabel: a.Label, Access: a.Text, AccessHelp: a.Help}
			if p := plan.Profile; p != nil && p.Action.Launch != nil && plan.Primary != 0 {
				j.LaunchApp = p.Name
			}
		}
	case *stream.Stopped:
		s.joinEnded = true
		if e.Error != nil {
			s.joinErr = e.Error.Message
			s.joinStopErr = e.Error
		}
	default:
		s.mu.Unlock()
		return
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
	return s.startJoin(inviteText, false)
}

// startJoin starts joining inviteText. retry says it answers a refusal's
// Try again: it then starts only while that refusal, for that invite, is
// still shown, since a link clicked meanwhile replaces both.
func (s *PotatoService) startJoin(inviteText string, retry bool) error {
	plan, err := planInvite(inviteText)
	if err != nil {
		s.update(func(state *UIState) {
			if state.Join.Phase != PhaseIdle && state.Join.Phase != PhaseError {
				// A join is running; a bad second invite doesn't change it.
				return
			}
			state.Invite = inviteText
			state.InviteFromLink = false
			s.joinPlan = joinplan.Plan{}
			state.Join = TunnelState{Phase: PhaseError, Message: err.Error()}
			state.JoinRefusal = nil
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
	if s.shutDown {
		s.mu.Unlock()
		return errClosing
	}
	if s.joinCancel != nil {
		s.mu.Unlock()
		return errors.New("joining is already running")
	}
	if s.state.LauncherBusy {
		// The join may add its server as the removal takes it out.
		s.mu.Unlock()
		return errors.New("wait until potato's servers are out of the SPT launcher")
	}
	if retry && (s.state.JoinRefusal == nil || !s.state.JoinRefusal.Retry || s.state.Invite != inviteText) {
		s.mu.Unlock()
		return errors.New("the invite changed; press Join server to join the one shown")
	}
	s.nextID++
	id := s.nextID
	ctx, cancel := context.WithCancel(context.Background())
	s.joinCancel = cancel
	s.joinID = id
	s.joinDone = make(chan struct{})
	s.joinLast, s.joinErr, s.joinEnded, s.joinPath, s.joinPathKind = "", "", false, "", ""
	s.joinStopErr, s.joinPlan, s.joinRunInvite = nil, plan, inviteText
	s.joinCommands, s.joinAcks, s.joinGame = 0, map[string]chan *stream.Ack{}, ""
	// A launch for an earlier join no longer marks this one.
	s.launchRun, s.state.LaunchBusy, s.state.LaunchError = 0, false, ""
	s.testRun, s.state.TestBusy, s.state.TestError = 0, false, ""
	s.state.LauncherMessage, s.state.LauncherError = "", ""
	s.state.JoinRefusal = nil
	// Still "from a link" only if it is the clicked link's text.
	s.state.InviteFromLink = s.state.InviteFromLink && s.state.Invite == inviteText
	s.state.Invite = inviteText
	s.state.Join = TunnelState{Phase: PhaseStarting, Run: id, Message: "connecting; host approval may be required"}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	proc, err := s.deps.Runner.StartJoin(ctx, joinArg, Output{
		Line:  func(line string) { s.handleJoinLine(id, line) },
		Event: func(ev any) { s.handleJoinEvent(id, plan, ev) },
	})
	if err != nil {
		s.finishJoin(id, ctx.Err() != nil, fmt.Errorf("couldn't start potato: %w", err))
		cancel()
		return err
	}
	s.mu.Lock()
	if s.joinID == id {
		s.joinProc = proc
	}
	s.mu.Unlock()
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
	s.joinProc = nil
	s.testRun, s.state.TestBusy, s.state.TestError = 0, false, ""
	close(s.joinDone)
	if failed(stopped, err, s.joinErr, s.joinEnded) {
		// A coded error before forwarding is a refusal, with its own
		// panel; one later is a connection that ended, except a game
		// that couldn't start, which can be tried again.
		if s.state.Join.Phase == PhaseStarting || s.joinStopErr != nil && s.joinStopErr.Code == codeLaunchFailed {
			s.state.JoinRefusal = describeJoinRefusal(s.joinStopErr, s.joinPlan)
		}
		s.state.Join = TunnelState{Phase: PhaseError, Run: id, Message: exitMessage(s.joinErr, s.joinLast, err)}
	} else {
		s.state.Join = TunnelState{Phase: PhaseIdle}
		if s.joinGame == stream.LaunchExited && !stopped {
			s.state.Join.Message = "the game closed, so the join stopped"
		}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	s.checkLauncherLater()
}

// RetryJoin joins the refused invite again, as the refusal offered.
func (s *PotatoService) RetryJoin() error {
	s.mu.Lock()
	r, text := s.state.JoinRefusal, s.joinRunInvite
	s.mu.Unlock()
	if r == nil || !r.Retry {
		return errors.New("there's no refused join to try again")
	}
	// A game that couldn't start isn't started again here: the Join
	// screen offers Launch and Change program once the ports forward.
	return s.startJoin(text, true)
}

// DismissJoinRefusal clears the join refusal.
func (s *PotatoService) DismissJoinRefusal() {
	s.update(func(state *UIState) {
		state.JoinRefusal = nil
		if state.Join.Phase == PhaseError {
			state.Join = TunnelState{Phase: PhaseIdle}
		}
	})
}

// StopJoin stops join run run; see StopHost.
func (s *PotatoService) StopJoin(run int64) { s.stopJoin(run, false) }

// stopJoin stops join run run, or with anyRun whichever is going.
func (s *PotatoService) stopJoin(run int64, anyRun bool) {
	s.mu.Lock()
	if s.joinCancel != nil && (anyRun || run == s.joinID) {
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
		state.InviteSeq++
		state.JoinRefusal = nil
		if err != nil {
			s.joinPlan = joinplan.Plan{}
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
	if s.deps.Settings == nil {
		s.update(func(state *UIState) { state.Theme = theme })
		return nil
	}
	// The theme in the state changes only once saved, under settingsMu:
	// a share saved meanwhile keeps it.
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.mu.Lock()
	share := s.savedShare
	s.mu.Unlock()
	if err := s.deps.Settings.Save(settings.Settings{Theme: theme, HostShare: share}); err != nil {
		return fmt.Errorf("couldn't save theme: %v", innermost(err))
	}
	s.update(func(state *UIState) {
		state.Theme = theme
		state.SettingsWarning = ""
	})
	return nil
}

// saveSettings remembers the host share for the next time the window
// opens. Saving it can fail without stopping anything; the window says so.
// Saves run one at a time, so the last one holds the latest share and
// theme.
func (s *PotatoService) saveSettings() {
	if s.deps.Settings == nil {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.mu.Lock()
	theme, share := s.state.Theme, s.state.HostShare
	if share == s.savedShare {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	err := s.deps.Settings.Save(settings.Settings{Theme: theme, HostShare: share})
	s.update(func(state *UIState) {
		if err != nil {
			state.SettingsWarning = hideHomes("couldn't remember the share to host: " + err.Error())
			return
		}
		s.savedShare = share
		state.SettingsWarning = ""
	})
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
	if errors.Is(err, protocol.ErrNotOwner) {
		return protocol.ErrNotOwner
	}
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
	s.closing.Store(true)
	s.mu.Lock()
	s.shutDown = true
	s.mu.Unlock()
	s.stopHost(0, true)
	s.stopJoin(0, true)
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

// mergePeersLocked shows the latest peers report on the allowed and
// -open friends it names; one it doesn't name wasn't active lately, and a
// friend blocked since isn't shown as connected.
func (s *PotatoService) mergePeersLocked() {
	friends := slices.Clone(s.state.Friends)
	for i, f := range friends {
		var p stream.PeerTraffic
		if f.Status != stream.GuestBlocked {
			p = s.hostPeers[f.ID]
		}
		friends[i].Path, friends[i].RxBytes, friends[i].TxBytes = p.Path, p.RxBytes, p.TxBytes
	}
	s.state.Friends = friends
}

// qualitySummary puts a join's quality report in words: the path and
// ping, then each UDP port's packets, out to the host and in from it,
// over the interval. warn says packets were dropped or a tunnel flow
// couldn't be opened.
func qualitySummary(q *stream.Quality) (summary string, warn bool) {
	parts := []string{cmp.Or(q.State, "unknown")}
	if q.LatencyMs > 0 {
		parts[0] += fmt.Sprintf(", %d ms", q.LatencyMs)
	}
	for _, u := range q.UDP {
		line := fmt.Sprintf("UDP %d: %d out, %d in", u.Port, u.Sent, u.Received)
		if u.Dropped > 0 {
			line += fmt.Sprintf(", %d dropped", u.Dropped)
		}
		if u.DialFailures > 0 {
			line += fmt.Sprintf(", %d tunnel flows failed", u.DialFailures)
		}
		parts = append(parts, line)
		warn = warn || u.Dropped > 0 || u.DialFailures > 0
	}
	summary = strings.Join(parts, " · ")
	if len(q.UDP) > 0 {
		summary += fmt.Sprintf(" (last %s)", plainSeconds(q.IntervalMs))
	}
	return summary, warn
}

// plainSeconds says ms as whole seconds, at least one.
func plainSeconds(ms int64) string {
	sec := max(ms/1000, 1)
	if sec == 1 {
		return "second"
	}
	return fmt.Sprintf("%d seconds", sec)
}
