// Command potato hosts or joins a game server over a tailcat tunnel.
//
//	potato host -tcp 7777 -udp 7777   # share the printed invite with friends
//	potato join <invite>              # then point the game at 127.0.0.1:7777
//
// It works with any game or server on TCP and/or UDP ports: a first start
// says which, with -app or -tcp/-udp. SPT/Tushonka + Fika, the first test
// target, has app-specific help (-app fika, and the SPT launcher on join).
package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	_ "github.com/thevariableK/Octo-Potato/internal/dllsearch"
	"github.com/thevariableK/Octo-Potato/internal/forward"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/selftest"
	"github.com/thevariableK/Octo-Potato/internal/session"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

const (
	defaultTCP = invite.DefaultTCP
	defaultUDP = invite.DefaultUDP

	// udpIdle is how long a quiet UDP flow survives, on both ends. Fika is
	// silent in menus, and an expired flow comes back from a new source port
	// on the host, which the game sees as a different peer. Host and join
	// must agree, or the shorter side breaks the session.
	udpIdle = 15 * time.Minute
)

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	// SIGTERM too, so a service manager or `kill` stops potato as Ctrl+C
	// does: closing the tunnel and releasing the share.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "host", "join", "link":
		// So logs and field-test reports say which build produced them.
		log.Printf("potato %s", buildVersion())
	}
	var err error
	switch os.Args[1] {
	case "host":
		err = runHost(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "join":
		err = runJoinIO(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "link":
		err = runLink(ctx, os.Args[2:], os.Stdin, os.Stdout)
	case "install":
		err = runInstall(os.Args[2:])
	case "uninstall":
		err = runUninstall(os.Args[2:])
	case "version", "-version", "--version":
		err = runVersion(os.Args[2:], os.Stdout)
	case "launcher":
		err = runLauncherCmd(os.Args[2:], os.Stdout)
	case "launch":
		err = runLaunchCmd(os.Args[2:], os.Stdout)
	case "apps":
		err = runAppsCmd(os.Args[2:], os.Stdout)
	case "shares":
		err = runSharesCmd(os.Args[2:], os.Stdout)
	case "share":
		err = runShareCmd(os.Args[2:], os.Stdin, os.Stdout)
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if errors.Is(err, errShown) {
		os.Exit(1)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  potato host [-app id] [-share name] [-tcp ports] [-udp ports] [-target 127.0.0.1]
            [-backend port] [-new|-restore] [-open] [-keep-guests[=digest]] [-copy=false]
            [-selftest] [-events json]
  potato apps [-json]  list the apps -app knows, their ports and what friends get
  potato host -key-file path [-friends path] ...
                       scripted mode: you manage the identity and guest list
  potato shares [-json]
                       list saved shares and whether each is running
  potato share remove [-confirm name] <name>
                       delete a stopped share (its invites stop working)
  potato share adopt <name>
                       move the default identity (plain potato host's) into a
                       saved share, keeping its invite and friends
  potato join [-tcp ports] [-udp ports] [-bind 127.0.0.1 [-expose]] [-key-file path]
            [-spt folder|off] [-launch] [-test] [-udp-stats] [-events json] <invite>
  potato launch [list [-json] | set <app> <program> | clear <app>]
                       which program join -launch starts for an app
  potato link <potato://invite>
                       confirm a clicked invite, then join (used by install)
  potato version [-json]
                       print which build this is (-json: and what it supports)
  potato install       make potato:// links open potato (Windows, no admin needed)
  potato uninstall     undo install
  potato launcher remove [-spt folder] [-dry-run] [-json]
                       take potato's servers out of the SPT launcher

examples:
  potato host -app jellyfin
  potato host -tcp 7777 -udp 7777
  potato join "potato://join/tc..."
  potato join -udp-stats "potato://join/tc..."   # detailed field-test logging
`)
}

func joinPorts(p []uint16) string { return joinplan.PortList(p) }

// portsPhrase names the shared ports for a sentence, leaving out a
// protocol without any: "TCP 7777 and UDP 7777", "UDP 34197".
func portsPhrase(tcp, udp []uint16) string {
	var parts []string
	if len(tcp) > 0 {
		parts = append(parts, "TCP "+joinPorts(tcp))
	}
	if len(udp) > 0 {
		parts = append(parts, "UDP "+joinPorts(udp))
	}
	if len(parts) == 0 {
		return "no ports"
	}
	return strings.Join(parts, " and ")
}

// pickBackend validates host -backend: it must be one of the shared TCP
// ports. Zero means the first TCP port (or none if no TCP is shared).
func pickBackend(flagVal uint, tcp []uint16) (uint16, error) {
	if flagVal == 0 {
		if len(tcp) > 0 {
			return tcp[0], nil
		}
		return 0, nil
	}
	if flagVal > 65535 || !slices.Contains(tcp, uint16(flagVal)) {
		return 0, fmt.Errorf("-backend %d isn't one of the shared TCP ports (%s)", flagVal, joinPorts(tcp))
	}
	return uint16(flagVal), nil
}

// checkTarget rejects host -target values that can't be a game server.
func checkTarget(a netip.Addr) error {
	switch {
	case a.IsUnspecified():
		return fmt.Errorf("-target %v is not a real address; use 127.0.0.1 or the game server's LAN IP", a)
	case a.IsMulticast():
		return fmt.Errorf("-target %v is a multicast address", a)
	}
	return nil
}

// checkBind refuses to listen beyond loopback unless asked. A non-loopback
// bind lets other machines on the friend's network use the tunnel.
func checkBind(a netip.Addr, expose bool) error {
	if a.IsLoopback() {
		return nil
	}
	if a.IsMulticast() {
		return fmt.Errorf("-bind %v is a multicast address", a)
	}
	if !expose {
		return fmt.Errorf("-bind %v would let other machines on your network use this tunnel to reach the host; pass -expose if that is intended", a)
	}
	log.Printf("warning: listening on %v; other machines on your network can reach the host's server through you", a)
	return nil
}

// runHost hosts until ctx ends. People's output goes to out, or with
// -events json to errOut while out carries the event stream; in is the
// console.
func runHost(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) (err error) {
	fs := flag.NewFlagSet("host", flag.ExitOnError)
	// No flag defaults: what a start shares comes from -app, these flags,
	// or the identity's record.
	tcpFlag := fs.String("tcp", "", "comma-separated TCP ports to share (default: the app's, or what this share shared last)")
	udpFlag := fs.String("udp", "", "comma-separated UDP ports to share (default: the app's, or what this share shared last)")
	targetFlag := fs.String("target", "127.0.0.1", "address the game server listens on")
	shareFlag := fs.String("share", "", "a saved share: its own identity, guest list and settings, reused on the next start")
	createOnly := fs.Bool("create-only", false, "start only if the named share does not already exist")
	appFlag := fs.String("app", "", "what you're sharing, from `potato apps`; custom for the ports you give (a named app is its own share)")
	var keepGuests keepFlag
	fs.Var(&keepGuests, "keep-guests", "let approved friends (or open mode) reach a changed target or added ports; =<digest> confirms only the change a refusal showed")
	keyFile := fs.String("key-file", defaultKeyFile(), "where to keep the host identity (empty: new invite every run); you manage the guest list yourself")
	fresh := fs.Bool("new", false, "generate a new identity, invalidating old invites")
	restore := fs.Bool("restore", false, "use the backup identity when the key file is missing (keeps the current invite)")
	open := fs.Bool("open", false, "let anyone with the invite in, without approving each friend")
	friendsFlag := fs.String("friends", "", "where to keep approved and blocked friends (default: next to -key-file)")
	copyInvite := fs.Bool("copy", true, "copy the invite to the clipboard")
	backendFlag := fs.Uint("backend", 0, "which shared TCP port is the game backend the launcher connects to (default: the first -tcp port)")
	selftestFlag := fs.Bool("selftest", false, "run a temporary built-in HTTP and UDP test server instead of sharing a game")
	verbose := fs.Bool("v", false, "verbose tunnel logging")
	eventsFlag := fs.String("events", "", "json: write events for programs to stdout, one per line, and everything else to stderr")
	fs.Parse(args)
	jsonEvents, err := eventsMode(*eventsFlag)
	if err != nil {
		return err
	}
	// ev stays nil without -events, and then emits nothing.
	var ev *events
	if jsonEvents {
		ev, out = newEvents(out), errOut
		ev.emit(newHello())
		defer func() { ev.stop(err) }()
	}
	// Console commands and the host's own messages write to out from
	// different goroutines; serialize them.
	out = &syncWriter{w: out}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Stopping (Ctrl+C, or stdin closing with -events) isn't a failure,
	// even during startup. This runs before the stopped event above.
	defer func() {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			err = nil
		}
	}()
	// With -events, a program stops the host by closing stdin, so stdin
	// is read from the start: closing it during startup stops potato
	// before it goes online. Commands wait in the channel until the
	// console runs.
	var commands chan string
	if jsonEvents {
		commands = make(chan string, 256)
		go func() {
			sc := bufio.NewScanner(in)
			for sc.Scan() {
				commands <- sc.Text()
			}
			why := "input closed"
			if err := sc.Err(); err != nil {
				why = err.Error()
			}
			log.Printf("stdin closed (%s); stopping", why)
			cancel()
			close(commands)
		}()
	}
	if jsonEvents {
		// Commands that came with an ID and won't run now are refused
		// before stopped. The console (below) has ended by then: it is
		// stopped before the tunnel closes and the share is released.
		defer func() {
			for {
				select {
				case line, ok := <-commands:
					if !ok {
						return
					}
					if cmd, ok := parseCommand(line); ok && cmd.ID != "" {
						ev.emit(newAck(cmd.ID, answer{err: errors.New("potato is stopping"), code: codeStopping}))
					}
				default:
					return
				}
			}
		}()
	}
	if fs.NArg() > 0 {
		if validDigest(strings.ToLower(fs.Arg(0))) {
			return fmt.Errorf("host: unexpected argument %q; to confirm a refusal, join it to the flag: -keep-guests=%s", fs.Arg(0), fs.Arg(0))
		}
		return fmt.Errorf("host: unexpected argument %q", fs.Arg(0))
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	mode := keysLoad
	switch {
	case *fresh && *restore:
		return errors.New("host: -new and -restore can't be combined")
	case *restore && *keyFile == "" && *shareFlag == "":
		return errors.New("host: -restore needs a key file to restore (-key-file is empty)")
	case *fresh:
		mode = keysNew
	case *restore:
		mode = keysRestore
	}
	var (
		hs      *hostSetup
		stSrv   *selftest.Server
		errPrep error
	)
	if *selftestFlag {
		hs, stSrv, errPrep = prepareSelfTestHost(*open, set)
		if errPrep != nil {
			return errPrep
		}
		defer stSrv.Close()
	} else {
		hs, errPrep = prepareHost(hostOpts{
			tcp: *tcpFlag, udp: *udpFlag, target: *targetFlag, backend: *backendFlag, set: set,
			keyFile: *keyFile, friends: *friendsFlag, share: *shareFlag, app: *appFlag, createOnly: *createOnly,
			open: *open, keepGuests: keepGuests.keep && keepGuests.digest == "", keepDigest: keepGuests.digest, mode: mode,
		})
		if errPrep != nil {
			return errPrep
		}
	}
	defer hs.Release()
	tcpPorts, udpPorts := hs.rec.ports("tcp"), hs.rec.ports("udp")
	target, backend := hs.rec.Target, hs.rec.backend()
	if !target.IsLoopback() {
		log.Printf("note: forwarding friends to %v, another machine on your network", target)
	}
	if hs.fikaDefaults {
		log.Printf("note: no -app or ports given, so sharing the ports this identity always shared (TCP %s, UDP %s, SPT/Fika's). `potato apps` lists other apps; -tcp/-udp share any ports", defaultTCP, defaultUDP)
	}

	friendsPath, store := hs.friendsPath, hs.store
	// guests sends the guest list, once the hosting event has gone out:
	// the reader learns which share the friends belong to first, and the
	// snapshot right after hosting includes anyone who arrived before.
	// One at a time: a list taken earlier must not be sent after a newer
	// one, or the reader would be left with the older.
	var (
		hosting  atomic.Bool
		guestsMu sync.Mutex
	)
	guests := func() {
		if !hosting.Load() {
			return
		}
		guestsMu.Lock()
		defer guestsMu.Unlock()
		ev.emit(newGuests(store))
	}
	store.OnPending = func(e access.Entry) {
		if *open {
			log.Printf("friend %s connected (open mode; `kick %s` to remove them)", e.Label(), access.ID(e.Key))
		} else {
			log.Printf("friend %s wants to join. Type `allow %s [name]` to let them in, or `deny %s`.", e.Label(), access.ID(e.Key), access.ID(e.Key))
		}
		guests()
	}

	h := &forward.HostTarget{Addr: target, TCPPorts: tcpPorts, UDPPorts: udpPorts, Logf: log.Printf,
		Admit: func(k key.NodePublic) bool { return !store.Blocked(k) }}
	s := &tailcat.Server{Logf: tunnelLogf(*verbose), UDPIdleTimeout: udpIdle, AllowClient: store.Allow}
	h.Peer = s.PeerKey
	h.Configure(s)
	kick := kicker{srv: s, host: h}

	keys, keyPath := hs.keys, hs.keyFile
	if keyPath != "" {
		s.Key, s.PresharedKey = keys.Node, keys.PSK
		s.Region = keys.Region
	} else {
		if keys.Region != nil {
			s.Region = keys.Region
		}
		log.Printf("no key file; this invite only works until potato exits")
	}
	if err := s.StartContext(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // stopped while starting
		}
		return fmt.Errorf("starting tunnel: %w", err)
	}
	defer s.Close()
	if ctx.Err() != nil {
		// Stopped while the tunnel started: don't announce it, or mark
		// the invite as shown.
		return ctx.Err()
	}

	if keyPath != "" && keys.Region == nil {
		if ci, err := tailcat.ParseAddr(s.TailcatAddr()); err == nil && len(ci.Region) == 1 {
			keys.Region = ci.Region[0]
			if err := saveKeys(keyPath, keys); err != nil {
				log.Printf("warning: could not pin relay region in %s: %v", keyPath, err)
			}
		}
	}

	link := invite.Format(s.TailcatAddr(), hs.tag, tcpPorts, udpPorts, backend)
	shareName := ""
	if hs.share != "" {
		shareName = fmt.Sprintf(" (share %q)", hs.share)
	}
	if p := hs.profile; p != nil {
		fmt.Fprintf(out, "\nSharing %s (%s).\nOn this side: %s\n", p.Name, p.Edition, p.Host)
	} else if hs.tag == apps.SelfTest {
		fmt.Fprintf(out, "\nRunning a built-in connection test (HTTP and UDP echo on 127.0.0.1; saved shares untouched).\n")
	}
	if ev == nil {
		fmt.Fprintf(out, "\nHosting %s on %s%s.\nSend this to your friends:\n\n  %s\n\n",
			portsPhrase(tcpPorts, udpPorts), target, shareName, link)
	} else {
		// The hosting event carries the invite; out is the companion's
		// visible log.
		fmt.Fprintf(out, "\nHosting %s on %s%s. The invite is ready to copy.\n",
			portsPhrase(tcpPorts, udpPorts), target, shareName)
	}
	if hs.resend() {
		fmt.Fprintf(out, "The ports changed since your last invite: send friends this new one, since old ones carry the earlier ports.\n")
	}
	resend := hs.resend()
	hs.InviteShown()
	fmt.Fprintf(out, "Your host ID is %s; a friend opening the link sees it too.\n", hostID(s.TailcatAddr()))
	if *open {
		fmt.Fprintf(out, "Share the invite privately: with -open, anyone who has it can join.\n")
	} else {
		fmt.Fprintf(out, "Share the invite privately: anyone who has it can ask to join.\n")
	}
	if *copyInvite {
		if err := copyToClipboard(link); err == nil {
			fmt.Fprintf(out, "(Copied to your clipboard. Clipboard history or sync may keep it; -copy=false turns this off.)\n")
		} else if !errors.Is(err, errors.ErrUnsupported) {
			log.Printf("couldn't copy the invite to the clipboard: %v", err)
		}
	}
	switch {
	case hs.share != "":
		fmt.Fprintf(out, "(The invite stays valid across restarts. `potato host -share %s` starts this share again; add -new to revoke the invite.)\n", hs.share)
	case keyPath != "":
		fmt.Fprintf(out, "(The invite stays valid across restarts; run with -new to revoke it.)\n")
	}
	if *open {
		fmt.Fprintf(out, "Open mode: anyone with the invite gets in. Type `kick <id>` to remove someone.\n")
	} else {
		fmt.Fprintf(out, "Each new friend needs your approval; you'll be asked here.\n")
	}
	if friendsPath == "" {
		fmt.Fprintf(out, "(No friends file: approvals last until potato exits.)\n")
	}
	fmt.Fprintf(out, "Type `help` for commands.\n\n")

	up := newHosting(hs.share, hs.rec)
	up.HostID, up.Invite, up.Open, up.Lasting, up.Resend = hostID(s.TailcatAddr()), link, *open, keyPath != "", resend
	ev.emit(up)
	hosting.Store(true)
	guests()

	if ev == nil {
		go runConsole(in, out, store, kick, *open, guests)
	} else {
		// stdin closing stops the host (see commands above): unlike
		// killing the process, that lets it close the tunnel, release the
		// share and end the stream with stopped.
		quit, consoleDone := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(consoleDone)
			for {
				// Stopping wins over queued commands: they are refused
				// instead (see the defer above).
				select {
				case <-ctx.Done():
					return
				case <-quit:
					return
				default:
				}
				select {
				case <-ctx.Done():
					return
				case <-quit:
					return
				case line, ok := <-commands:
					if !ok {
						return
					}
					runEventsCommand(line, store, kick, ev, out, guests)
				}
			}
		}()
		// Registered after the tunnel's and the share lock's defers, so
		// it runs before them: no command changes the guest list once
		// the share is released.
		defer func() {
			close(quit)
			<-consoleDone
		}()
	}
	if len(tcpPorts) > 0 {
		what := "your server"
		if hs.profile != nil {
			what = hs.profile.Name
		}
		report := func(p uint16, problem string) { ev.emit(newPort(target, p, problem)) }
		go func() {
			watchReady(ctx, log.Printf, report, target, checkReady(ctx, log.Printf, report, target, tcpPorts, what), readyRecheck)
		}()
	}

	var lastOversize, lastTCPRefused, lastUDPRefused uint64
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			logPeers(s, store, ev)
			// A kick racing a new connection can leave it open: close it.
			h.CloseUnadmitted()
			if tcp, udp := h.Refused(); tcp > lastTCPRefused || udp > lastUDPRefused {
				lim := h.EffectiveLimits()
				log.Printf("refused %d TCP connections and %d UDP packets in the last 30s: from someone kicked, or past the limits (%d TCP connections and %d UDP flows per friend, %d and %d in all)",
					tcp-lastTCPRefused, udp-lastUDPRefused, lim.TCPPerPeer, lim.UDPPerPeer, lim.TCP, lim.UDP)
				lastTCPRefused, lastUDPRefused = tcp, udp
			}
			if n := store.Suppressed(); n > 0 {
				log.Printf("%d more join requests weren't announced (rate limit); type `list` to see them", n)
				guests()
			}
			if n := store.OpenRefused(); n > 0 {
				log.Printf("-open turned away %d newcomers: it has let in %d guests you haven't approved or kicked; kick some to make room, or restart with -new", n, access.MaxOpen)
			}
			if n := h.Oversize(); n > lastOversize {
				log.Printf("udp: dropped %d packets from the game server in the last 30s: too big for the tunnel (max %d bytes)", n-lastOversize, tailcat.MaxUDPPayload)
				lastOversize = n
			}
		}
	}
}

// stoppedOnPurpose reports whether err, a join's, only says it was
// stopped: by Ctrl+C or a signal (parent ended), or by stdin closing.
// context.Canceled from anywhere else is a failure.
func stoppedOnPurpose(err error, parent context.Context, stdinClosed *atomic.Bool) bool {
	return errors.Is(err, context.Canceled) && (parent.Err() != nil || stdinClosed.Load())
}

// peerActive is how recent a friend's last WireGuard handshake must be
// for logPeers to count them: WireGuard uses no session older than 3
// minutes, and a friend who left stays in the status until the host
// restarts or kicks them.
const peerActive = 3 * time.Minute

// logPeers logs how each friend active recently is reached, and sends the
// same as a peers event, without addresses.
func logPeers(s interface{ Status() *ipnstate.Status }, store *access.Store, ev *events) {
	st := s.Status()
	if st == nil {
		return
	}
	peers := stream.Peers{Type: stream.TypePeers, Peers: []stream.PeerTraffic{}}
	for _, p := range st.Peer {
		if p.LastHandshake.IsZero() || time.Since(p.LastHandshake) > peerActive {
			continue
		}
		path, kind := "relay "+cmp.Or(p.Relay, "(unknown)"), stream.PathRelayed
		if p.CurAddr != "" {
			path, kind = "direct "+p.CurAddr, stream.PathDirect
		}
		id := access.ID(p.PublicKey)
		who := id
		if e, err := store.Lookup(who); err == nil {
			who = e.Label()
		}
		log.Printf("friend %s: %s, rx %d tx %d", who, path, p.RxBytes, p.TxBytes)
		peers.Peers = append(peers.Peers, stream.PeerTraffic{ID: id, Path: kind, RxBytes: p.RxBytes, TxBytes: p.TxBytes})
	}
	slices.SortFunc(peers.Peers, func(a, b stream.PeerTraffic) int { return strings.Compare(a.ID, b.ID) })
	ev.emit(peers)
}

// runJoin is `potato join` on the process's own stdin, stdout and stderr.
func runJoin(ctx context.Context, args []string) error {
	return runJoinIO(ctx, args, os.Stdin, os.Stdout, os.Stderr)
}

// runJoinIO joins until ctx ends. People's output goes to out, or with
// -events json to errOut while out carries the event stream; then closing
// in stops the join.
func runJoinIO(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) (err error) {
	fs := flag.NewFlagSet("join", flag.ExitOnError)
	tcpFlag := fs.String("tcp", defaultTCP, "comma-separated TCP ports to forward (default: from the invite)")
	udpFlag := fs.String("udp", defaultUDP, "comma-separated UDP ports to forward (default: from the invite)")
	bindFlag := fs.String("bind", "127.0.0.1", "local address to listen on")
	expose := fs.Bool("expose", false, "allow a non-loopback -bind, sharing the tunnel with your network")
	keyFile := fs.String("key-file", defaultClientKeyFile(), "where to keep your ID, so hosts' approvals stick (empty: new ID every run)")
	sptFlag := fs.String("spt", "auto", "SPT folder whose launcher gets this server added; auto looks next to potato.exe; off to skip")
	udpStats := fs.Bool("udp-stats", false, "log a UDP summary every minute, including healthy and idle ones (for field tests)")
	verbose := fs.Bool("v", false, "verbose tunnel logging")
	launchFlag := fs.Bool("launch", false, "start the invite's app once the ports forward (`potato launch` sets which program); closing it ends the join")
	testFlag := fs.Bool("test", false, "run the built-in TCP and UDP check once a connection-test invite (`potato host -selftest`) forwards")
	eventsFlag := fs.String("events", "", "json: write events for programs to stdout, one per line, and everything else to stderr; closing stdin stops")
	fs.Parse(args)
	jsonEvents, err := eventsMode(*eventsFlag)
	if err != nil {
		return err
	}
	// ev stays nil without -events, and then emits nothing.
	var ev *events
	if jsonEvents {
		ev, out = newEvents(out), errOut
		ev.emit(newHello())
		defer func() { ev.stop(err) }()
	}
	// Multiple goroutines (join setup, background launcher wait, and
	// join commands) write human output to out; serialize them.
	out = &syncWriter{w: out}
	// Stopping (Ctrl+C, or stdin closing with -events) isn't a failure.
	// This runs before the stopped event above. It asks the context join
	// was given, and stdin, not ctx: ctx is replaced below by contexts
	// join cancels itself on the way out.
	parent := ctx
	var stdinClosed atomic.Bool
	defer func() {
		if stoppedOnPurpose(err, parent, &stdinClosed) {
			err = nil
		}
	}()
	// The app join starts, if asked to: its exit or failure ends the
	// join through ended.
	ended := make(chan error, 1)
	game := &gameLaunch{ev: ev, end: func(err error) {
		select {
		case ended <- err:
		default:
		}
	}}
	defer game.close()
	tester := &joinTester{ev: ev}
	defer tester.close()
	if jsonEvents {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		// The reader must keep stdin open (a pipe, not the null device)
		// for as long as the join should run. Its lines are commands.
		// Commands run one at a time, and none once join is ending: an
		// answer must not follow the stopped event. Join waits here for
		// a command that is running.
		// A connection test takes seconds, so it runs beside the reader,
		// which must notice stdin closing; join cancels it on the way out.
		var (
			cmdMu sync.Mutex
			tests sync.WaitGroup
		)
		ending := false
		defer func() {
			cmdMu.Lock()
			ending = true
			cmdMu.Unlock()
			stop()
			tests.Wait()
		}()
		go func() {
			sc := bufio.NewScanner(in)
			for sc.Scan() {
				cmdMu.Lock()
				switch line := sc.Text(); {
				case ending:
				case isTestCommand(line):
					tests.Go(func() { runJoinCommand(line, game, tester, ev, out) })
				default:
					runJoinCommand(line, game, tester, ev, out)
				}
				cmdMu.Unlock()
			}
			why := "input closed"
			if err := sc.Err(); err != nil {
				why = err.Error()
			}
			log.Printf("stdin closed (%s); stopping", why)
			stdinClosed.Store(true)
			stop()
		}()
	}
	if fs.NArg() == 0 {
		return errors.New("join: missing invite")
	}
	// Go's flag package stops at the first positional argument or "--".
	// When "--" wasn't used, catch flags typed after the invite so they
	// aren't silently ignored, without rejecting dash-prefixed chat text
	// or echoing an invite in the error message.
	afterDoubleDash := len(args) > len(fs.Args()) && args[len(args)-len(fs.Args())-1] == "--"
	if !afterDoubleDash {
		for _, a := range fs.Args() {
			if len(a) > 1 && len(a) <= 32 && strings.HasPrefix(a, "-") &&
				!strings.ContainsAny(a, " \t\r\n") &&
				!strings.Contains(strings.ToLower(a), "potato://") {
				return fmt.Errorf("join: put flags like %s before the invite", a)
			}
		}
	}
	inv, err := invite.Parse(strings.Join(fs.Args(), " "))
	if err != nil {
		return &codedError{Code: "invite-invalid", Msg: err.Error(), Err: err}
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	plan, err := joinplan.Resolve(inv, *tcpFlag, *udpFlag, set)
	if errors.Is(err, joinplan.ErrDamaged) || errors.Is(err, joinplan.ErrNoPorts) && !set["tcp"] && !set["udp"] {
		// Unlike a clicked link or the companion, join can take the ports.
		return &codedError{Code: "invite-invalid", Msg: err.Error() + ", or give the ports with -tcp and -udp", Err: err}
	}
	if err != nil {
		return err // -tcp or -udp: the flags are wrong, not the invite
	}
	tcpPorts, udpPorts := plan.TCP, plan.UDP
	// The app connects to its primary endpoint: without one, it can't.
	if plan.Primary != 0 {
		game.setApp(plan.Profile)
	}
	tester.setEnabled(plan.IsSelfTest())
	if *testFlag && !plan.IsSelfTest() {
		return &codedError{Code: codeTestUnavailable, Msg: "-test: this invite isn't for a connection test"}
	}
	if *launchFlag {
		// Say so now, not after the host's approval.
		if plan.Profile == nil || plan.Profile.Action.Launch == nil || plan.Primary == 0 {
			return &codedError{Code: codeLaunchUnavailable, Msg: "-launch: this invite isn't for an app potato can start (`potato launch` lists them)"}
		}
		if _, err := executableFor(*plan.Profile); err != nil {
			return err
		}
	}
	switch {
	case inv.Warning != "" && !inv.HasPorts && !inv.Tagged:
		log.Printf("warning: %s; using default ports", inv.Warning)
	case inv.Warning != "":
		log.Printf("warning: %s", inv.Warning) // e.g. a bad backend port; the invite's ports still apply
	}
	if l := plan.AppLabel(); l != "" {
		log.Printf("app: %s", l)
	}
	if plan.Note != "" {
		log.Printf("note: %s", plan.Note)
	}
	// The host's tunnel silently drops ports it doesn't share (no reset), so
	// a mismatch looks like a hang rather than a refusal. Say so up front.
	if inv.HasPorts {
		for _, d := range []struct {
			name      string
			mine, inv []uint16
		}{{"tcp", tcpPorts, inv.TCP}, {"udp", udpPorts, inv.UDP}} {
			for _, p := range d.mine {
				if !slices.Contains(d.inv, p) {
					log.Printf("warning: the host doesn't share %s port %d; connections to it will time out", d.name, p)
				}
			}
		}
	}
	bind, err := netip.ParseAddr(*bindFlag)
	if err != nil {
		return fmt.Errorf("-bind: %w", err)
	}
	if err := checkBind(bind, *expose); err != nil {
		return err
	}

	// Bind every local port now, before waiting (perhaps minutes) for the
	// host's approval: a port already taken, e.g. by a local SPT server,
	// should fail at once. The forwarders take the sockets over later; on
	// any earlier return they are closed.
	res, err := reservePorts(bind, tcpPorts, udpPorts)
	if err != nil {
		return err
	}
	defer res.closeUnused()

	var ck key.NodePrivate
	if *keyFile != "" {
		if ck, err = loadOrCreateClientKey(*keyFile); err != nil {
			return err
		}
	} else {
		ck = key.NewNode()
		log.Printf("no key file; the host will have to approve you again next time")
	}
	// Every client for this session uses the same key, so after a
	// reconnect the host still recognizes (and has approved) us.
	newClient := func() *tailcat.Client {
		return &tailcat.Client{Server: inv.Addr, Key: ck, Logf: tunnelLogf(*verbose)}
	}
	c := newClient()

	id := access.ID(ck.Public())
	ev.emit(joiningEvent{
		Type: stream.TypeJoining, HostID: hostID(inv.Addr), App: inv.App, Ports: endpoints(tcpPorts, udpPorts),
		Bind: bind.String(), ID: id, Lasting: *keyFile != "",
	})
	log.Printf("connecting... (your ID is %s)", id)
	waiting := func() { ev.emit(waitingEvent{Type: stream.TypeWaiting, ID: id}) }
	if _, err := waitForHost(ctx, c, id, waiting); err != nil {
		c.Close()
		return err
	}
	if ctx.Err() != nil {
		c.Close()
		return ctx.Err()
	}
	log.Printf("connected to the host")
	ev.emit(connectionEvent{Type: stream.TypeConnection, State: stream.StateConnected})

	// UDP forwarders, so a reconnect can clear their dial backoff.
	var (
		fwdMu   sync.Mutex
		udpFwds []*forward.UDPForwarder
	)
	sess := session.New(c, func() session.Client { return newClient() })
	sess.OnChange = func(st session.Status) {
		ev.emit(newConnection(st))
		switch st.State {
		case session.Connecting:
			log.Printf("reconnected to the host; your game should recover on its own (reconnect #%d)", st.Reconnects)
			// The tunnel works again: don't let a dial backoff from the
			// outage keep dropping the game's packets.
			fwdMu.Lock()
			for _, u := range udpFwds {
				u.ResetBackoff()
			}
			fwdMu.Unlock()
		case session.Lost:
			log.Printf("connection %s. Retrying until they're back...", st)
			log.Printf("(if the host removed you, they can let you back in with `allow %s`)", id)
		default:
			log.Printf("connection: %s", st)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// On every return: stop the session and forwarders, wait for them,
	// and only then close the tunnel, so nothing swaps in a new client
	// after the close.
	defer func() {
		// No launch or test once the ports start closing.
		game.close()
		tester.close()
		cancel()
		wg.Wait()
		sess.Close()
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		sess.Run(ctx)
	}()
	errc := make(chan error, len(tcpPorts)+len(udpPorts))

	tcpLns, udpConns := res.take()
	for i, p := range tcpPorts {
		ln := tcpLns[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			errc <- forward.ServeTCP(ctx, ln, func(ctx context.Context) (net.Conn, error) {
				return sess.DialTCPPort(ctx, p)
			}, log.Printf)
		}()
	}
	for i, p := range udpPorts {
		uc := udpConns[i]
		u := &forward.UDPForwarder{
			Conn:        uc,
			Dial:        func(ctx context.Context) (net.Conn, error) { return sess.DialUDPPort(ctx, p) },
			IdleTimeout: udpIdle,
			Logf:        log.Printf,
		}
		fwdMu.Lock()
		udpFwds = append(udpFwds, u)
		fwdMu.Unlock()
		wg.Add(2)
		go func() {
			defer wg.Done()
			errc <- u.Serve(ctx)
		}()
		go func() {
			defer wg.Done()
			reportUDP(ctx, p, u, *udpStats)
		}()
	}

	if ev != nil {
		fwds := make([]interface{ Stats() forward.Stats }, len(udpFwds))
		for i, u := range udpFwds {
			fwds[i] = u
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reportQuality(ctx, ev, sess.Status, udpPorts, fwds)
		}()
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	fmt.Fprintf(out, "\nForwarding %s on %s.\n", portsPhrase(tcpPorts, udpPorts), bind)
	show := bind
	if show.IsUnspecified() {
		show = netip.MustParseAddr("127.0.0.1")
	}
	// Ready before the forwarding event: a program may ask to launch or
	// run the connection test as soon as it reads it.
	game.setReady(netip.AddrPortFrom(show, plan.Primary))
	if plan.IsSelfTest() {
		tester.setReady(ctx, netip.AddrPortFrom(show, plan.TCP[0]), netip.AddrPortFrom(show, plan.UDP[0]))
	}
	ev.emit(newForwarding(show, tcpPorts, udpPorts))
	// The launcher may be edited in the background, once it closes. That
	// ends with join, and finishes before join reports stopped: no edit
	// is cut short and no launcher event comes after stopped.
	octx, ocancel := context.WithCancel(ctx)
	if wait := offer(octx, out, ev, plan, show, *sptFlag, set["spt"]); wait != nil {
		defer func() {
			game.close() // no launch while the ports are about to close
			ocancel()
			select {
			case <-wait:
			case <-time.After(5 * time.Second):
			}
		}()
	}
	defer ocancel()
	fmt.Fprintln(out)
	if *testFlag {
		if a := tester.run(); a.err != nil {
			fmt.Fprintln(out, a.String())
		} else if s := a.String(); s != "" {
			fmt.Fprintln(out, s)
		}
	}
	if *launchFlag {
		// A program may have asked first, with the launch command.
		a, _, watch := game.start()
		if watch != nil {
			watch()
		}
		if a.err != nil && a.code != codeLaunchRunning && a.code != codeStopping {
			return &codedError{Code: cmp.Or(a.code, codeLaunchFailed), Msg: a.err.Error()}
		}
	}

	select {
	case <-ctx.Done():
	case err = <-errc:
	case err = <-ended:
	}
	return err
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// pinger is the part of tailcat.Client waitForHost needs.
type pinger interface {
	Ping(ctx context.Context) (tailcat.PingResult, error)
}

// waitForHost pings until the host lets us in. The host can't tell us
// "pending approval" (unapproved clients are silently ignored), and an
// offline host looks the same, so the hint covers both.
//
// Only a ping timeout means "keep waiting". Any other error (the relay
// can't be reached, the local tunnel failed to start) is retried a few
// times in case the network is coming up, then reported.
//
// waiting, if set, runs once, when the first ping goes unanswered.
func waitForHost(ctx context.Context, c pinger, id string, waiting func()) (tailcat.PingResult, error) {
	hinted := false
	fails := 0
	for {
		t0 := time.Now()
		pr, err := c.Ping(ctx)
		if err == nil {
			return pr, nil
		}
		if ctx.Err() != nil {
			return pr, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			fails = 0
			if !hinted {
				hinted = true
				log.Printf("waiting for the host. If they haven't let you in yet, tell them your ID: %s", id)
				log.Printf("(they type `allow %s`). Still waiting means the host is offline or hasn't approved you.", id)
				if waiting != nil {
					waiting()
				}
			}
			continue
		}
		fails++
		if fails >= maxSetupFailures {
			return pr, &codedError{Code: "connect-failed", Msg: fmt.Sprintf("can't start the connection: %v", err), Err: err}
		}
		log.Printf("can't reach the relay (%v); retrying", err)
		// Don't spin on errors that come back instantly.
		if wait := pingRetryFloor - time.Since(t0); wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return pr, ctx.Err()
			}
		}
	}
}

// pingRetryFloor is the minimum time between failed setup attempts, and
// maxSetupFailures how many in a row are tolerated (about 15s).
var (
	pingRetryFloor   = 3 * time.Second
	maxSetupFailures = 5
)

// plainDuration formats d for people: "minute", "30s".
func plainDuration(d time.Duration) string {
	if d == time.Minute {
		return "minute"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

// qualityEvery is how often join sends a quality event with -events json.
// A variable for tests.
var qualityEvery = 15 * time.Second

// reportQuality sends, every qualityEvery, the session's state and latest
// ping and each UDP port's traffic since the last report: ports[i] is
// fwds[i]'s.
func reportQuality(ctx context.Context, ev *events, status func() session.Status, ports []uint16, fwds []interface{ Stats() forward.Stats }) {
	t := time.NewTicker(qualityEvery)
	defer t.Stop()
	prev := make([]forward.Stats, len(fwds))
	for i, u := range fwds {
		prev[i] = u.Stats()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		st := status()
		q := stream.Quality{Type: stream.TypeQuality, State: st.State.String(), IntervalMs: qualityEvery.Milliseconds(), UDP: []stream.UDPTraffic{}}
		if st.State == session.Direct || st.State == session.Relayed {
			q.LatencyMs = st.Latency.Milliseconds()
		}
		for i, u := range fwds {
			cur := u.Stats()
			d := cur.Sub(prev[i])
			prev[i] = cur
			q.UDP = append(q.UDP, stream.UDPTraffic{Port: ports[i], Sent: d.Sent, Received: d.Received, Dropped: d.Dropped(), DialFailures: d.DialFailures, Flows: d.Flows})
		}
		ev.emit(q)
	}
}

// udpReportEvery is how often join checks a UDP forwarder for trouble.
var udpReportEvery = time.Minute

// reportUDP logs a forwarder's counters for each interval in which packets
// were dropped or tunnel dials failed, so trouble shows up in potato's
// window rather than only as rubber-banding in the game. Healthy intervals
// log nothing unless always is set (join -udp-stats), which logs every
// interval, marking ones with no traffic as idle: field tests use that to
// tell whether a menu pause really left the UDP flow quiet.
func reportUDP(ctx context.Context, port uint16, u interface{ Stats() forward.Stats }, always bool) {
	t := time.NewTicker(udpReportEvery)
	defer t.Stop()
	prev := u.Stats()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := u.Stats()
		d := cur.Sub(prev)
		switch {
		case d.Problems():
			log.Printf("udp %d, last %s: %s", port, plainDuration(udpReportEvery), d)
		case always && d.Sent == 0 && d.Received == 0:
			log.Printf("udp %d, last %s: idle (no packets either way); %d flows open", port, plainDuration(udpReportEvery), d.Flows)
		case always:
			log.Printf("udp %d, last %s: %s", port, plainDuration(udpReportEvery), d)
		}
		prev = cur
	}
}

func tunnelLogf(verbose bool) func(string, ...any) {
	if verbose {
		return log.Printf
	}
	return func(string, ...any) {}
}
