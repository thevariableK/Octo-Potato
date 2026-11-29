// Command potato hosts or joins a game server over a tailcat tunnel.
//
//	potato host                 # share the printed invite with friends
//	potato join <invite>        # then point the game at 127.0.0.1
//
// Defaults match SPT/Tushonka + Fika: TCP 6969 (backend) and UDP 25565 (raid).
package main

import (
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
	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/forward"
	"github.com/thevariableK/literate-octo-potato/internal/invite"
)

const (
	defaultTCP = "6969"
	defaultUDP = "25565"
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

// hostKeys is persisted so the invite stays the same across restarts.
type hostKeys struct {
	Node key.NodePrivate      `json:"node"`
	PSK  tailcat.PresharedKey `json:"psk"`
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
				return k, fmt.Errorf("reading %s: %w (use -new to replace it)", path, err)
			}
			return k, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return hostKeys{}, err
		}
	}
	k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return k, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return k, err
	}
	return k, os.WriteFile(path, b, 0o600)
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
		Logf:  tunnelLogf(*verbose),
		OnTCP: h.OnTCP,
		OnUDP: h.OnUDP,
		// Fika is quiet in menus; keep flows long enough that a raid's UDP
		// session isn't remapped to a new source port mid-lobby.
		UDPIdleTimeout: 15 * time.Minute,
	}
	if *keyFile != "" {
		k, err := loadOrCreateKeys(*keyFile, *fresh)
		if err != nil {
			return err
		}
		s.Key, s.PresharedKey = k.Node, k.PSK
	}
	if err := s.StartContext(ctx); err != nil {
		return fmt.Errorf("starting tunnel: %w", err)
	}
	defer s.Close()

	fmt.Printf("\nHosting TCP %s and UDP %s on %s.\nSend this to your friends:\n\n  %s\n\n",
		*tcpFlag, *udpFlag, target, invite.Format(s.TailcatAddr()))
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
		path := "relay " + p.Relay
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
			Conn: uc,
			Dial: func(ctx context.Context) (net.Conn, error) { return c.DialUDPPort(ctx, p) },
			Logf: log.Printf,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errc <- u.Serve(ctx)
		}()
	}

	fmt.Printf("\nForwarding TCP %s and UDP %s on %s.\nIn the launcher, add a server at %s:%d and play.\n\n",
		*tcpFlag, *udpFlag, bind, bind, firstOr(tcpPorts, 6969))

	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	cancel()
	wg.Wait()
	return err
}

func firstOr(p []uint16, d uint16) uint16 {
	if len(p) > 0 {
		return p[0]
	}
	return d
}

func tunnelLogf(verbose bool) func(string, ...any) {
	if verbose {
		return log.Printf
	}
	return func(string, ...any) {}
}
