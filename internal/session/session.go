// Package session keeps a friend's tunnel to the host healthy.
//
// A tailcat.Client registers with the host once and never notices if the
// host restarts, kicks it, or drops off the network: its connections just
// stall. Session watches the link with periodic disco pings (which also
// nudge the connection from the relay onto a direct path), reports the
// path and latency as they change, and when the host stops answering it
// replaces the client with a fresh one and waits for the host to come
// back. Dials always go through the current client, so new game
// connections recover on their own once the host is reachable again.
package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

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
	return [...]string{"connecting", "relayed", "direct", "lost"}[s]
}

// Status is a snapshot of the link.
type Status struct {
	State   State
	Latency time.Duration // last successful ping
	Path    string        // direct endpoint or relay region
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

// Session supervises the tunnel. Create it with New, then call Run.
type Session struct {
	// NewClient makes a fresh, unstarted client (same key, same invite).
	NewClient func() Client
	// Interval between health pings. Zero means 5s.
	Interval time.Duration
	// PingTimeout bounds each health ping. Zero means 4s.
	PingTimeout time.Duration
	// LostAfter is how many failed pings in a row mean the host is gone.
	// Zero means 3.
	LostAfter int
	// OnChange, if set, is called when the State or path changes.
	OnChange func(Status)

	mu     sync.Mutex
	client Client
	status Status
}

// New returns a session using an already-connected client c.
func New(c Client, newClient func() Client) *Session {
	return &Session{NewClient: newClient, client: c, status: Status{State: Connecting, Since: time.Now()}}
}

// Status returns the current link status.
func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Session) current() Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// DialTCPPort dials through the current client.
func (s *Session) DialTCPPort(ctx context.Context, port uint16) (net.Conn, error) {
	return s.current().DialTCPPort(ctx, port)
}

// DialUDPPort dials through the current client.
func (s *Session) DialUDPPort(ctx context.Context, port uint16) (tailcat.ConnPacketConn, error) {
	return s.current().DialUDPPort(ctx, port)
}

// Close closes the current client.
func (s *Session) Close() error { return s.current().Close() }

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
	case r.DERPRegionCode != "":
		return Relayed, "relay " + r.DERPRegionCode
	}
	return Relayed, "relay"
}

// Run supervises the link until ctx is done.
func (s *Session) Run(ctx context.Context) {
	interval := cmpOr(s.Interval, 5*time.Second)
	timeout := cmpOr(s.PingTimeout, 4*time.Second)
	lostAfter := s.LostAfter
	if lostAfter <= 0 {
		lostAfter = 3
	}
	fails := 0
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		pctx, cancel := context.WithTimeout(ctx, timeout)
		r, err := s.current().DiscoPing(pctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			fails = 0
			st, path := classify(r)
			s.setStatus(st, time.Duration(r.LatencySeconds*float64(time.Second)), path)
		} else if fails++; fails >= lostAfter {
			s.setStatus(Lost, 0, "")
			if !s.reconnect(ctx, timeout) {
				return
			}
			fails = 0
			continue // check the new link right away
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reconnect replaces the client and waits until the host answers, with
// backoff. It reports false if ctx ended first.
func (s *Session) reconnect(ctx context.Context, timeout time.Duration) bool {
	backoff := time.Second
	for {
		nc := s.NewClient()
		// Ping (the meow handshake) re-registers us with a host that
		// restarted; it is what the host's AllowClient sees.
		pctx, cancel := context.WithTimeout(ctx, max(timeout, 10*time.Second))
		_, err := nc.Ping(pctx)
		cancel()
		if err == nil {
			s.mu.Lock()
			old := s.client
			s.client = nc
			s.status.Reconnects++
			s.mu.Unlock()
			// Closing the old client ends its stalled connections, so
			// forwarders notice and redial through the new one.
			old.Close()
			s.setStatus(Connecting, 0, "")
			return true
		}
		nc.Close()
		if ctx.Err() != nil {
			return false
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			// Fast failure (no network): back off so we don't spin.
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return false
			}
			backoff = min(backoff*2, 30*time.Second)
		}
	}
}

func cmpOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
