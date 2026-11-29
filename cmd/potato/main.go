// Command potato hosts or joins a game server over a tailcat tunnel.
//
//	potato host                 # share the printed invite with friends
//	potato join <invite>        # then point the game at 127.0.0.1
//
// Defaults match SPT/Tushonka + Fika: TCP 6969 (backend) and UDP 25565 (raid).
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/forward"
	"github.com/thevariableK/literate-octo-potato/internal/invite"
)

const (
	defaultTCP = "6969"
	defaultUDP = "25565"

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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch os.Args[1] {
	case "host":
		err = runHost(ctx, os.Args[2:])
	case "join":
		err = runJoin(ctx, os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  potato host [-tcp 6969] [-udp 25565] [-target 127.0.0.1] [-key-file path] [-new]
  potato join [-tcp 6969] [-udp 25565] [-bind 127.0.0.1] <invite>
`)
}

func parsePorts(s string) ([]uint16, error) {
	var out []uint16
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.ParseUint(f, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid port %q", f)
		}
		out = append(out, uint16(n))
	}
	return out, nil
}

func joinPorts(p []uint16) string {
	if len(p) == 0 {
		return "none"
	}
	s := make([]string, len(p))
	for i, x := range p {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

// hostKeys is persisted so the invite stays the same across restarts. The
// address embeds the full DERP region, so that is pinned too; otherwise a
// restart could pick a different "nearest" region and change the invite.
type hostKeys struct {
	Node   key.NodePrivate      `json:"node"`
	PSK    tailcat.PresharedKey `json:"psk"`
	Region *tailcfg.DERPRegion  `json:"region,omitempty"`
}

func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".host-key-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func saveKeys(path string, k hostKeys) error {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

func defaultKeyFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "potato", "host-key.json")
}

func loadOrCreateKeys(path string, fresh bool) (hostKeys, error) {
	if !fresh {
		b, err := os.ReadFile(path)
		if err == nil {
			var k hostKeys
			if err := json.Unmarshal(b, &k); err != nil {
				return k, fmt.Errorf("reading %s: %w (use -new to replace it, which revokes old invites)", path, err)
			}
			if k.Node.IsZero() || k.PSK.IsZero() {
				return k, fmt.Errorf("%s is missing its node or psk key (use -new to replace it, which revokes old invites)", path)
			}
			return k, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return hostKeys{}, err
		}
	}
	k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
	return k, saveKeys(path, k)
}

func runHost(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("host", flag.ExitOnError)
	tcpFlag := fs.String("tcp", defaultTCP, "comma-separated TCP ports to share")
	udpFlag := fs.String("udp", defaultUDP, "comma-separated UDP ports to share")
	targetFlag := fs.String("target", "127.0.0.1", "address the game server listens on")
	keyFile := fs.String("key-file", defaultKeyFile(), "where to keep the host identity (empty: new invite every run)")
	fresh := fs.Bool("new", false, "generate a new identity, invalidating old invites")
	verbose := fs.Bool("v", false, "verbose tunnel logging")
	fs.Parse(args)

	tcpPorts, err := parsePorts(*tcpFlag)
	if err != nil {
		return err
	}
	udpPorts, err := parsePorts(*udpFlag)
	if err != nil {
		return err
	}
	target, err := netip.ParseAddr(*targetFlag)
	if err != nil {
		return fmt.Errorf("-target: %w", err)
	}

	h := &forward.HostTarget{Addr: target, TCPPorts: tcpPorts, UDPPorts: udpPorts, Logf: log.Printf}
	s := &tailcat.Server{
		Logf:           tunnelLogf(*verbose),
		OnTCP:          h.OnTCP,
		OnUDP:          h.OnUDP,
		UDPIdleTimeout: udpIdle,
	}
	var keys hostKeys
	if *keyFile != "" {
		keys, err = loadOrCreateKeys(*keyFile, *fresh)
		if err != nil {
			return err
		}
		s.Key, s.PresharedKey = keys.Node, keys.PSK
		s.Region = keys.Region
	} else {
		log.Printf("no key file; this invite only works until potato exits")
	}
	if err := s.StartContext(ctx); err != nil {
		return fmt.Errorf("starting tunnel: %w", err)
	}
	defer s.Close()

	if *keyFile != "" && keys.Region == nil {
		if ci, err := tailcat.ParseAddr(s.TailcatAddr()); err == nil && len(ci.Region) == 1 {
			keys.Region = ci.Region[0]
			if err := saveKeys(*keyFile, keys); err != nil {
				log.Printf("warning: could not pin relay region in %s: %v", *keyFile, err)
			}
		}
	}

	fmt.Printf("\nHosting TCP %s and UDP %s on %s.\nSend this to your friends:\n\n  %s\n\n",
		joinPorts(tcpPorts), joinPorts(udpPorts), target, invite.Format(s.TailcatAddr()))
	if *keyFile != "" {
		fmt.Printf("(The invite stays valid across restarts; run with -new to revoke it.)\n\n")
	}

	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			logPeers(s)
		}
	}
}

func logPeers(s *tailcat.Server) {
	st := s.Status()
	if st == nil {
		return
	}
	for _, p := range st.Peer {
		if p.LastHandshake.IsZero() {
			continue
		}
		path := "relay " + cmp.Or(p.Relay, "(unknown)")
		if p.CurAddr != "" {
			path = "direct " + p.CurAddr
		}
		log.Printf("peer %s: %s, rx %d tx %d", p.PublicKey.ShortString(), path, p.RxBytes, p.TxBytes)
	}
}

func runJoin(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("join", flag.ExitOnError)
	tcpFlag := fs.String("tcp", defaultTCP, "comma-separated TCP ports to forward")
	udpFlag := fs.String("udp", defaultUDP, "comma-separated UDP ports to forward")
	bindFlag := fs.String("bind", "127.0.0.1", "local address to listen on")
	verbose := fs.Bool("v", false, "verbose tunnel logging")
	fs.Parse(args)
	if fs.NArg() == 0 {
		return errors.New("join: missing invite")
	}
	// Go's flag package stops at the first positional argument, so a flag
	// typed after the invite would be silently ignored.
	for _, a := range fs.Args() {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("join: put flags like %s before the invite", a)
		}
	}
	addr, err := invite.Parse(strings.Join(fs.Args(), " "))
	if err != nil {
		return err
	}
	tcpPorts, err := parsePorts(*tcpFlag)
	if err != nil {
		return err
	}
	udpPorts, err := parsePorts(*udpFlag)
	if err != nil {
		return err
	}
	bind, err := netip.ParseAddr(*bindFlag)
	if err != nil {
		return fmt.Errorf("-bind: %w", err)
	}

	c := &tailcat.Client{Server: addr, Logf: tunnelLogf(*verbose)}
	defer c.Close()

	log.Printf("connecting...")
	pr, err := c.Ping(ctx)
	if err != nil {
		return fmt.Errorf("could not reach host (is `potato host` running?): %w", err)
	}
	log.Printf("connected via relay (%v round trip); a direct path is negotiated in the background", pr.Latency.Round(time.Millisecond))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errc := make(chan error, len(tcpPorts)+len(udpPorts))

	for _, p := range tcpPorts {
		ln, err := net.Listen("tcp", netip.AddrPortFrom(bind, p).String())
		if err != nil {
			return fmt.Errorf("listen tcp %d (is something else using it, e.g. a local server?): %w", p, err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errc <- forward.ServeTCP(ctx, ln, func(ctx context.Context) (net.Conn, error) {
				return c.DialTCPPort(ctx, p)
			}, log.Printf)
		}()
	}
	for _, p := range udpPorts {
		uc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(bind, p)))
		if err != nil {
			return fmt.Errorf("listen udp %d: %w", p, err)
		}
		u := &forward.UDPForwarder{
			Conn:        uc,
			Dial:        func(ctx context.Context) (net.Conn, error) { return c.DialUDPPort(ctx, p) },
			IdleTimeout: udpIdle,
			Logf:        log.Printf,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errc <- u.Serve(ctx)
		}()
	}

	fmt.Printf("\nForwarding TCP %s and UDP %s on %s.\n", joinPorts(tcpPorts), joinPorts(udpPorts), bind)
	if len(tcpPorts) > 0 {
		show := bind
		if show.IsUnspecified() {
			show = netip.MustParseAddr("127.0.0.1")
		}
		fmt.Printf("In the launcher, add a server at %s and play.\n", netip.AddrPortFrom(show, tcpPorts[0]))
	}
	fmt.Println()

	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	cancel()
	wg.Wait()
	return err
}

func tunnelLogf(verbose bool) func(string, ...any) {
	if verbose {
		return log.Printf
	}
	return func(string, ...any) {}
}
