// Package session keeps a friend's tunnel to the host healthy.
//
// A tailcat.Client registers with the host once and never notices if the
// host restarts, kicks it, or drops off the network: its connections just
// stall. Session watches the link with periodic disco pings (which also
// nudge the connection from the relay onto a direct path), reports the
// path and latency as they change, and when the host stops answering it
// closes the client and keeps trying fresh ones until the host is back.
// Dials go through the current client, waiting while there is none, so new
// game connections recover on their own once the host is reachable again.
package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tailscale/tailcat"
	"tailscale.com/ipn/ipnstate"
)

// Client is the part of tailcat.Client a Session uses.
type Client interface {
	Ping(ctx context.Context) (tailcat.PingResult, error)
	DiscoPing(ctx context.Context) (*ipnstate.PingResult, error)
	DialTCPPort(ctx context.Context, port uint16) (net.Conn, error)
	DialUDPPort(ctx context.Context, port uint16) (tailcat.ConnPacketConn, error)
	Close() error
}

// State is the link's condition.
type State int

const (
	Connecting State = iota
	Relayed
	Direct
	Lost
)

func (s State) String() string {
	names := [...]string{"connecting", "relayed", "direct", "lost"}
	if s < 0 || int(s) >= len(names) {
		return fmt.Sprintf("State(%d)", int(s))
	}
	return names[s]
}

// Status is a snapshot of the link.
type Status struct {
	State   State
	Latency time.Duration // last successful ping
	Path    string        // direct endpoint, relay region, or peer relay
	// Since is when State last changed.
	Since time.Time
	// Reconnects counts how many times the client was replaced.
	Reconnects int
}

func ms(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	return d.Round(time.Millisecond).String()
}

func (s Status) String() string {
	switch s.State {
	case Direct:
		return fmt.Sprintf("direct to %s, %s", s.Path, ms(s.Latency))
	case Relayed:
		return fmt.Sprintf("relayed via %s, %s (looking for a direct path)", s.Path, ms(s.Latency))
	case Lost:
		return "lost: the host is offline, restarted, or removed you"
	}
	return "connecting"
}

// ErrClosed is returned by dials after Close.
var ErrClosed = errors.New("session closed")

// Defaults for the Session tunables.
const (
	DefaultInterval    = 5 * time.Second
	DefaultPingTimeout = 6 * time.Second
	DefaultLostAfter   = 3
)

// Session supervises the tunnel. Create it with New, then call Run.
type Session struct {
	// NewClient makes a fresh, unstarted client (same key, same invite).
	NewClient func() Client
	// Interval between health pings.
	Interval time.Duration
	// PingTimeout bounds each health ping. The ping that would declare
	// the link lost gets twice this, to ride out a congested relay
	// before tearing down working connections.
	PingTimeout time.Duration
	// LostAfter is how many failed pings in a row mean the host is gone.
	LostAfter int
	// RetryDelay is the pause between reconnect attempts that timed out
	// (host still gone), so each try isn't a full client rebuild back to
	// back. Fast failures back off exponentially from it, up to 30s.
	RetryDelay time.Duration
	// OnChange, if set, is called when the State or path changes.
	OnChange func(Status)

	mu       sync.Mutex
	client   Client        // nil while reconnecting
	ready    chan struct{} // closed while client != nil
	closedCh chan struct{} // closed once on Close to wake Run/reconnect
	closed   bool
	status   Status
}

// New returns a session using an already-connected client c.
func New(c Client, newClient func() Client) *Session {
	ready := make(chan struct{})
	close(ready)
	return &Session{
		NewClient: newClient,
		client:    c,
		ready:     ready,
		closedCh:  make(chan struct{}),
		status:    Status{State: Connecting, Since: time.Now()},
	}
}

// Status returns the current link status.
func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// current returns the live client, waiting while the session reconnects.
func (s *Session) current(ctx context.Context) (Client, error) {
	for {
		s.mu.Lock()
		c, ready, closed := s.client, s.ready, s.closed
		s.mu.Unlock()
		if closed {
			return nil, ErrClosed
		}
		if c != nil {
			return c, nil
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the host to come back: %w", ctx.Err())
		}
	}
}

// DialTCPPort dials through the current client. While the host is lost it
// waits (bounded by ctx) rather than failing, so callers don't spin.
func (s *Session) DialTCPPort(ctx context.Context, port uint16) (net.Conn, error) {
	c, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	return c.DialTCPPort(ctx, port)
}

// DialUDPPort is like DialTCPPort for UDP flows.
func (s *Session) DialUDPPort(ctx context.Context, port uint16) (tailcat.ConnPacketConn, error) {
	c, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	return c.DialUDPPort(ctx, port)
}

// Close closes the session's client. A reconnect in progress discards the
// client it was trying, and later dials fail with ErrClosed.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	c := s.client
	s.client = nil
	if s.closedCh != nil {
		close(s.closedCh)
	}
	select {
	case <-s.ready:
	default:
		close(s.ready) // wake waiting dials so they see closed
	}
	s.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

func (s *Session) setStatus(st State, lat time.Duration, path string) {
	s.mu.Lock()
	prev := s.status
	s.status.Latency = lat
	changed := prev.State != st || (path != "" && prev.Path != path)
	if path != "" {
		s.status.Path = path
	}
	if prev.State != st {
		s.status.State = st
		s.status.Since = time.Now()
	}
	cur := s.status
	s.mu.Unlock()
	if changed && s.OnChange != nil {
		s.OnChange(cur)
	}
}

func classify(r *ipnstate.PingResult) (State, string) {
	switch {
	case r.Endpoint != "":
		return Direct, r.Endpoint
	case r.PeerRelay != "":
		return Relayed, "peer relay " + r.PeerRelay
	}
	if code := printable(r.DERPRegionCode); code != "" {
		if strings.Trim(code, "0123456789") == "" {
			// A relay known only by number: "relayed via 1" reads as
			// nothing.
			return Relayed, "relay " + code
		}
		return Relayed, code
	}
	return Relayed, "relay"
}

// printable keeps the first 32 printable characters of s. A relay's region
// code comes from the relay map, which the invite carries, so whoever made
// the invite chose it: it is printed to the terminal, where control
// characters could rewrite what the friend sees.
func printable(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == 32 {
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}

func durOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Run supervises the link until ctx is done or the session is closed.
func (s *Session) Run(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if s.closedCh != nil {
		go func() {
			select {
			case <-s.closedCh:
				cancel()
			case <-runCtx.Done():
			}
		}()
	}
	interval := durOr(s.Interval, DefaultInterval)
	timeout := durOr(s.PingTimeout, DefaultPingTimeout)
	lostAfter := s.LostAfter
	if lostAfter <= 0 {
		lostAfter = DefaultLostAfter
	}
	fails := 0
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		c, err := s.current(runCtx)
		if err != nil {
			return
		}
		pt := timeout
		if fails == lostAfter-1 {
			pt = 2 * timeout // last chance before tearing the link down
		}
		pctx, pcancel := context.WithTimeout(runCtx, pt)
		r, err := c.DiscoPing(pctx)
		pcancel()
		if runCtx.Err() != nil {
			return
		}
		if err == nil {
			fails = 0
			st, path := classify(r)
			s.setStatus(st, time.Duration(r.LatencySeconds*float64(time.Second)), path)
		} else if fails++; fails >= lostAfter {
			if !s.reconnect(runCtx, c) {
				return
			}
			fails = 0
			continue // check the new link right away
		}
		select {
		case <-runCtx.Done():
			return
		case <-t.C:
		}
	}
}

// reconnect drops the dead client old and tries fresh ones until the host
// answers. It reports false if ctx ended or the session was closed first.
func (s *Session) reconnect(ctx context.Context, old Client) bool {
	// Close the old client before trying a new one. They share a node key,
	// and while the old one is still sending (a game keeps talking during
	// an outage) the relay can route the host's replies to it instead of
	// to the new client, so the new handshake would keep timing out.
	s.mu.Lock()
	if s.closed || s.client != old {
		s.mu.Unlock()
		return false
	}
	s.client = nil
	s.ready = make(chan struct{})
	s.mu.Unlock()
	old.Close() // ends stalled conns; forwarders' redials wait in current()
	s.setStatus(Lost, 0, "")

	delay := durOr(s.RetryDelay, 2*time.Second)
	backoff := delay
	for {
		if ctx.Err() != nil || s.isClosed() {
			return false
		}
		nc := s.NewClient()
		// Ping (the meow handshake) registers us with a host that
		// restarted; it is what the host's AllowClient sees.
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := nc.Ping(pctx)
		cancel()
		if err == nil {
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				nc.Close()
				return false
			}
			s.client = nc
			s.status.Reconnects++
			close(s.ready)
			s.mu.Unlock()
			s.setStatus(Connecting, 0, "")
			return true
		}
		nc.Close()
		if ctx.Err() != nil || s.isClosed() {
			return false
		}
		wait := delay
		if !errors.Is(err, context.DeadlineExceeded) {
			// Fast failure (no network): back off so we don't spin.
			wait, backoff = backoff, min(backoff*2, 30*time.Second)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return false
		}
	}
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}
