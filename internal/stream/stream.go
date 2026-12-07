// Package stream is the event stream `potato host -events json` and
// `potato join -events json` write to stdout, one JSON object per line: the
// CLI encodes these types and the companion decodes them with Decode, so
// the two can't drift apart.
//
// Every event has a "type". The first is hello and the last is stopped. A
// host sends hosting before any guests or port event; a join sends joining,
// then waiting (if the host doesn't answer at once), connection events and
// forwarding. Schema changes when an event or field is removed or
// redefined; new events and fields can appear within a schema, and readers
// ignore what they don't know.
//
// Stdout carries the private invite (and, in refusal details, file paths),
// so a reader must never log it. Closing stdin stops the CLI cleanly, so a
// reader must give it a pipe and keep it open. A host also reads commands
// there, and acknowledges each with an ack event (see Command).
package stream

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Schema is the stream's version: 1 had host events only, 2 adds join, 3
// adds host commands with acknowledgements. New events, such as join's
// launcher event, appear within a version: a reader that doesn't know one
// ignores it.
const Schema = 3

// Event types.
const (
	TypeHello      = "hello"
	TypeHosting    = "hosting"
	TypeGuests     = "guests"
	TypePort       = "port"
	TypeJoining    = "joining"
	TypeWaiting    = "waiting"
	TypeConnection = "connection"
	TypeForwarding = "forwarding"
	TypeLauncher   = "launcher"
	TypeLaunch     = "launch"
	TypeTest       = "test"
	TypeQuality    = "quality"
	TypePeers      = "peers"
	TypeAck        = "ack"
	TypeStopped    = "stopped"
)

// Endpoint is a protocol and port, as `potato shares -json` also writes it.
type Endpoint struct {
	Proto string `json:"proto"` // "tcp" or "udp"
	Port  uint16 `json:"port"`
}

func (e Endpoint) String() string { return e.Proto + " " + strconv.Itoa(int(e.Port)) }

// Hello opens the stream: the reader checks it as it checked `potato
// version -json` before starting the process.
type Hello struct {
	Type    string `json:"type"`
	Schema  int    `json:"schema"`
	Build   string `json:"build"`
	Catalog string `json:"catalog"`
}

// Hosting says the share is up, with what friends need. App, Target, Ports
// and Primary have the shape `potato shares -json` uses.
type Hosting struct {
	Type string `json:"type"`
	// Share is the saved share's name; "" for the default identity or a
	// scripted -key-file.
	Share   string     `json:"share"`
	App     string     `json:"app"`
	Target  string     `json:"target"`
	Ports   []Endpoint `json:"ports"`
	Primary *Endpoint  `json:"primary,omitempty"`
	HostID  string     `json:"hostId"`
	// Invite is the private invite. Keep it out of logs.
	Invite string `json:"invite"`
	// Open is -open: anyone holding the invite gets in.
	Open bool `json:"open"`
	// Lasting says the invite survives restarts (there is a key file).
	Lasting bool `json:"lasting"`
	// Resend says the ports changed since friends got their invite, so
	// they need this one.
	Resend bool `json:"resend"`
}

// Guests is the whole guest list, sent after hosting and after each
// change: a reader never has to apply differences. A friend whose request
// the rate limit kept from being announced appears in the next snapshot,
// at the latest within 30 seconds.
type Guests struct {
	Type   string  `json:"type"`
	Open   bool    `json:"open"`
	Guests []Guest `json:"guests"`
}

// Guest statuses.
const (
	GuestPending = "pending"
	GuestAllowed = "allowed"
	GuestBlocked = "blocked"
	// GuestOpen is someone -open let in for this run only.
	GuestOpen = "open"
)

type Guest struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Status string    `json:"status"`
	Since  time.Time `json:"since"`
}

// Port reports a shared TCP port's check: whether something accepts
// connections there, which isn't proof the app is ready. Each port is
// reported once at the start and again when a failing one starts
// accepting; a port that later stops isn't noticed.
type Port struct {
	Type      string `json:"type"`
	Proto     string `json:"proto"`
	Port      uint16 `json:"port"`
	Address   string `json:"address"`
	Accepting bool   `json:"accepting"`
	// Problem says why not, when not accepting.
	Problem string `json:"problem,omitempty"`
}

// Joining says what potato join is about to do, once the invite is read
// and the local ports are reserved.
type Joining struct {
	Type   string `json:"type"`
	HostID string `json:"hostId"`
	// App is the app the invite names, "" for none.
	App string `json:"app"`
	// Ports are the ones forwarded, after -tcp and -udp.
	Ports []Endpoint `json:"ports"`
	Bind  string     `json:"bind"`
	// ID is this friend's ID, for the host to approve.
	ID string `json:"id"`
	// Lasting says the ID survives restarts (there is a key file), so an
	// approval does too.
	Lasting bool `json:"lasting"`
}

// Waiting says the host hasn't answered: it hasn't approved this friend
// yet, or it is offline. It comes once, before connected.
type Waiting struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Connection states.
const (
	// StateConnected is the first, once the host answers.
	StateConnected = "connected"
	StateRelayed   = "relayed"
	StateDirect    = "direct"
	// StateLost: the host is offline, restarted or removed this friend;
	// potato keeps retrying.
	StateLost = "lost"
	// StateConnecting follows a reconnect, once the new tunnel answers.
	StateConnecting = "connecting"
)

// Connection is the tunnel's state. Path and latency come with relayed
// and direct; a direct path is the host's IP address and port.
type Connection struct {
	Type      string `json:"type"`
	State     string `json:"state"`
	Path      string `json:"path,omitempty"`
	LatencyMs int64  `json:"latencyMs,omitempty"`
	// Reconnects counts how often the tunnel was rebuilt.
	Reconnects int `json:"reconnects"`
}

// Quality is a join's connection over the last interval, sent every
// IntervalMs milliseconds (15 seconds) while forwarding: the session's state (a
// Connection state) and latest ping, and each forwarded UDP port's
// traffic in that interval. Like Peers, it is a newer event within schema
// 3, and names no addresses.
type Quality struct {
	Type       string `json:"type"`
	State      string `json:"state"`
	LatencyMs  int64  `json:"latencyMs"`
	IntervalMs int64  `json:"intervalMs"`
	// UDP lists the forwarded UDP ports, in the order joined.
	UDP []UDPTraffic `json:"udp"`
}

// UDPTraffic is one forwarded UDP port's datagrams in an interval: Sent
// from the game to the host, Received back, and Dropped on the way, for
// any reason (forward.Stats). Flows is how many are open at its end.
type UDPTraffic struct {
	Port         uint16 `json:"port"`
	Sent         uint64 `json:"sent"`
	Received     uint64 `json:"received"`
	Dropped      uint64 `json:"dropped"`
	DialFailures uint64 `json:"dialFailures"`
	Flows        int    `json:"flows"`
}

// Peers is how the host reaches each friend active in the last 3
// minutes (a WireGuard handshake), sent every 30 seconds while hosting:
// the path (PathDirect or PathRelayed) and the bytes carried since the
// host first saw them this run. A friend quiet that long is left out, as
// one who left is. It names no addresses.
type Peers struct {
	Type  string        `json:"type"`
	Peers []PeerTraffic `json:"peers"`
}

// Peer paths.
const (
	PathDirect  = "direct"
	PathRelayed = "relayed"
)

type PeerTraffic struct {
	// ID is the friend's ID, as in Guests.
	ID      string `json:"id"`
	Path    string `json:"path"`
	RxBytes int64  `json:"rxBytes"`
	TxBytes int64  `json:"txBytes"`
}

// Forwarding says the local ports are ready for the app.
type Forwarding struct {
	Type      string         `json:"type"`
	Addresses []LocalAddress `json:"addresses"`
}

type LocalAddress struct {
	Proto   string `json:"proto"`
	Port    uint16 `json:"port"`
	Address string `json:"address"`
}

// Command is one line a program writes to `potato host -events json`'s
// stdin: a console command, as a person types it ("allow 1a2b3c Alice",
// "kick Alice", "list"), with an ID the program picks. The host runs
// commands in order, once it is hosting, and answers each with an Ack
// carrying the same ID, after any guests snapshot the command caused.
// Lines that aren't JSON objects run as typed, unacknowledged; a JSON line
// without an ID is ignored. A command still waiting when potato stops is
// acknowledged with the code "stopping", before stopped; one written after
// stopping began may get no answer.
type Command struct {
	ID   string `json:"id"`
	Line string `json:"line"`
}

// Ack answers a Command. Error is nil when the command did what it says,
// and Message is then the reply people would see in a terminal. Otherwise
// Error says why not; its codes are "unknown-command" and "stopping", and
// other failures (no such friend, a name in use, an approval that couldn't
// be saved) have none.
type Ack struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Message string `json:"message"`
	// Friend is the full ID of the friend the command acted on, if any.
	Friend string `json:"friend,omitempty"`
	// Warning qualifies a command that worked: a block that couldn't be
	// saved lasts only until potato restarts.
	Warning string `json:"warning,omitempty"`
	Error   *Error `json:"error"`
}

// Stopped ends the stream. Error is nil when potato was stopped, and
// otherwise why it ended, refusals included. Flags potato can't parse
// fail before hello: the stream is empty and the exit code nonzero.
type Stopped struct {
	Type  string `json:"type"`
	Error *Error `json:"error"`
}

// Error is an error for programs: Code is stable (empty when the error has
// none: show Message), Message is for people, and Details, for some codes,
// describes the refusal: an AudienceChange for "audience-change", an
// IdentityAdopted for "identity-adopted", and a LocalPort for a join's
// "port-busy" and "port-unavailable".
type Error struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Details json.RawMessage `json:"details,omitempty"`
}

// Service is what a share serves, as `potato shares -json` also writes it.
type Service struct {
	App     string     `json:"app"`
	Target  string     `json:"target"`
	Ports   []Endpoint `json:"ports"`
	Primary *Endpoint  `json:"primary,omitempty"`
}

// AudienceChange describes an "audience-change" refusal: starting would
// let friends who already have access (or, in open mode, anyone with the
// existing invite) reach a service they couldn't before. Starting again
// with -keep-guests=<Digest> confirms exactly this change; if anything in
// it changed meanwhile, potato refuses again with a fresh digest.
type AudienceChange struct {
	// Share is the share's name; "" is the default identity.
	Share string `json:"share"`
	// KeyFile is the share's identity.
	KeyFile string `json:"keyFile"`
	// Recorded is what the share last shared; null when nothing was
	// recorded (an unknown baseline).
	Recorded *Service `json:"recorded"`
	// Requested is what this start would share.
	Requested Service `json:"requested"`
	// Open is the requested access mode (-open). InviteHolders is whether
	// anyone holding the current invite gets in: open mode on an identity
	// that already has an invite.
	Open          bool `json:"open"`
	InviteHolders bool `json:"inviteHolders"`
	// Approved and Blocked are the saved decisions, as friend IDs, sorted.
	Approved []string `json:"approved"`
	Blocked  []string `json:"blocked"`
	// Digest confirms this refusal, as -keep-guests=<Digest>.
	Digest string `json:"digest,omitempty"`
}

// Launcher states: what join did with the SPT launcher's server list.
const (
	// LauncherAdded, LauncherUpdated and LauncherPresent: the entry is
	// there, new, changed to Address, or as it was.
	LauncherAdded   = "added"
	LauncherUpdated = "updated"
	LauncherPresent = "present"
	// LauncherWaiting: the launcher is open and would undo a change. join
	// adds the entry once it closes, and sends another launcher event.
	LauncherWaiting = "waiting"
	// LauncherManual: potato didn't add it; Reason says why.
	LauncherManual = "manual"
)

// Launcher reasons, for LauncherManual.
const (
	// LauncherNotFound: no SPT folder beside potato.exe or in the working
	// directory (-spt auto).
	LauncherNotFound = "not-found"
	// LauncherOff: -spt off.
	LauncherOff = "off"
	// LauncherUndetectable: off Windows potato can't tell whether the
	// launcher is open, so with -spt auto it doesn't edit its settings.
	LauncherUndetectable = "undetectable"
	// LauncherError: finding, checking or changing its settings failed;
	// stderr says how.
	LauncherError = "error"
)

// Launcher is what join did with the SPT launcher, after forwarding: for
// an invite whose app the launcher plays, an older untagged invite with
// TCP ports, and an invite for custom ports when -spt names a folder.
// Name is the host's entry: as it is in the launcher (renamed, perhaps)
// once potato added or found it, otherwise the name potato would give it.
// Address is what it points at, and what to add by hand. Neither names
// files. Older potato versions don't send it.
type Launcher struct {
	Type    string `json:"type"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Launch states: what became of the application join started (`potato
// join -launch`, or the launch command).
const (
	// LaunchStarted: it is running, and its exit ends the join.
	LaunchStarted = "started"
	// LaunchExited: it ended, with Code if known; the join stops.
	LaunchExited = "exited"
	// LaunchFailed: it couldn't be started (Message says why); the join
	// stops with code "launch-failed", releasing its ports.
	LaunchFailed = "failed"
)

// Launch is what became of the application join started. App is its
// catalog ID. Neither it nor Message names the executable or any other
// file: paths are the friend's own. Older potato versions don't send it.
type Launch struct {
	Type    string `json:"type"`
	State   string `json:"state"`
	App     string `json:"app"`
	Code    *int   `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// TestResult is the outcome of a join's built-in connection test (`potato
// join -test`, or the `test` command). It names no addresses or file paths.
type TestResult struct {
	Type        string `json:"type"`
	TCPOK       bool   `json:"tcpOk"`
	TCPMs       int64  `json:"tcpMs,omitempty"`
	TCPError    string `json:"tcpError,omitempty"`
	UDPSent     int    `json:"udpSent"`
	UDPReceived int    `json:"udpReceived"`
	UDPBigOK    bool   `json:"udpBigOk"`
	UDPAvgMs    int64  `json:"udpAvgMs,omitempty"`
	UDPJitterMs int64  `json:"udpJitterMs,omitempty"`
	UDPError    string `json:"udpError,omitempty"`
	Summary     string `json:"summary"`
	OK          bool   `json:"ok"`
}

// LocalPort is the port a join couldn't listen on, on this machine: Proto
// "tcp" or "udp", Port, and Bind, the address it listens on.
type LocalPort struct {
	Proto string `json:"proto"`
	Port  uint16 `json:"port"`
	Bind  string `json:"bind"`
}

// IdentityAdopted describes an "identity-adopted" refusal: the default
// identity moved to a saved share (`potato share adopt`), with its invite
// and friends.
type IdentityAdopted struct {
	// Share is where it moved: start that with -share Share.
	Share string `json:"share"`
	// Removed says the share has since been removed, and its invite with
	// it: only a new identity (-new) is left.
	Removed bool `json:"removed"`
}

// ErrNotEvent is a line that isn't a JSON object with a type.
var ErrNotEvent = errors.New("not an event")

// Decode reads one line of the stream. It returns a *Hello, *Hosting,
// *Guests, *Port, *Joining, *Waiting, *Connection, *Forwarding, *Launcher,
// *Launch, *Quality, *Peers, *Ack or *Stopped; nil, with no error, for a type this package doesn't know (a
// newer CLI's); and an error wrapping ErrNotEvent for anything else.
func Decode(line []byte) (any, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil || head.Type == "" {
		return nil, fmt.Errorf("%w: %d bytes", ErrNotEvent, len(line))
	}
	var ev any
	switch head.Type {
	case TypeHello:
		ev = new(Hello)
	case TypeHosting:
		ev = new(Hosting)
	case TypeGuests:
		ev = new(Guests)
	case TypePort:
		ev = new(Port)
	case TypeJoining:
		ev = new(Joining)
	case TypeWaiting:
		ev = new(Waiting)
	case TypeConnection:
		ev = new(Connection)
	case TypeForwarding:
		ev = new(Forwarding)
	case TypeLauncher:
		ev = new(Launcher)
	case TypeLaunch:
		ev = new(Launch)
	case TypeTest:
		ev = new(TestResult)
	case TypeQuality:
		ev = new(Quality)
	case TypePeers:
		ev = new(Peers)
	case TypeAck:
		ev = new(Ack)
	case TypeStopped:
		ev = new(Stopped)
	default:
		return nil, nil
	}
	if err := json.Unmarshal(line, ev); err != nil {
		// Don't quote the line: it may hold the invite.
		return nil, fmt.Errorf("%w: a %s event that doesn't parse", ErrNotEvent, head.Type)
	}
	return ev, nil
}
