// Package forward bridges local game ports and a tailcat tunnel.
//
// The host side (HostHandlers) accepts tunnel connections and flows and
// proxies them to the game server on the host's machine. The join side
// (ServeTCP, UDPForwarder) listens on the friend's loopback interface, so the
// game can be pointed at 127.0.0.1, and carries traffic through the tunnel.
package forward

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/wgengine/filter"
)

// Logf is a printf-style logger.
type Logf func(format string, args ...any)

// HostTarget proxies tunnel traffic to local game ports.
type HostTarget struct {
	// Addr is the address the game server listens on, usually 127.0.0.1.
	// It is an explicit IPv4 address because "localhost" may resolve to ::1,
	// where a server bound to 0.0.0.0 never sees the packets.
	Addr     netip.Addr
	TCPPorts []uint16
	UDPPorts []uint16
	Logf     Logf

	oversize       atomic.Uint64
	oversizeWarned atomic.Bool
}

// Configure installs h on s: the OnTCP/OnUDP handlers, plus tailcat's packet
// filter restricted to the shared ports. The filter is defense in depth: a
// probe to any other port is dropped inside the tunnel and never reaches a
// handler. It must be called before s starts.
func (h *HostTarget) Configure(s *tailcat.Server) {
	s.OnTCP = h.OnTCP
	s.OnUDP = h.OnUDP
	// Non-nil even when empty: a nil list would admit every port.
	s.ServedTCPPorts = portRanges(h.TCPPorts)
	s.ServedUDPPorts = portRanges(h.UDPPorts)
}

func portRanges(ports []uint16) []filter.PortRange {
	r := make([]filter.PortRange, 0, len(ports))
	for _, p := range ports {
		r = append(r, filter.PortRange{First: p, Last: p})
	}
	return r
}

// OnTCP is suitable for tailcat.Server.OnTCP.
func (h *HostTarget) OnTCP(port uint16) func(net.Conn) {
	if !contains(h.TCPPorts, port) {
		return nil
	}
	target := netip.AddrPortFrom(h.Addr, port).String()
	return func(c net.Conn) {
		up, err := net.DialTimeout("tcp", target, 5*time.Second)
		if err != nil {
			h.Logf("tcp %d: dial %s: %v", port, target, err)
			c.Close()
			return
		}
		tailcat.ProxyConns(c, up)
	}
}

// OnUDP is suitable for tailcat.Server.OnUDP.
func (h *HostTarget) OnUDP(port uint16) func(tailcat.ConnPacketConn) {
	if !contains(h.UDPPorts, port) {
		return nil
	}
	target := net.UDPAddrFromAddrPort(netip.AddrPortFrom(h.Addr, port))
	return func(c tailcat.ConnPacketConn) {
		up, err := net.DialUDP("udp", nil, target)
		if err != nil {
			h.Logf("udp %d: dial %s: %v", port, target, err)
			c.Close()
			return
		}
		proxyPackets(c, up, func(n int) {
			if h.oversizeWarned.CompareAndSwap(false, true) {
				h.Logf("udp %d: game server %s", port, OversizeHint(n))
			}
			h.oversize.Add(1)
		})
	}
}

// Oversize reports how many datagrams from the game server were dropped
// for exceeding the tunnel's packet size.
func (h *HostTarget) Oversize() uint64 { return h.oversize.Load() }

// maxPayload is the largest datagram the tunnel delivers. Larger ones are
// silently lost inside it (measured: 1232 passes, 1233 never does, in
// either direction), so they are dropped and counted before sending.
const maxPayload = tailcat.MaxUDPPayload

// proxyPackets is tailcat.ProxyPacketConns, except datagrams from game too
// big for the tunnel are dropped and reported via oversize instead of
// vanishing inside it.
func proxyPackets(tunnel, game tailcat.ConnPacketConn, oversize func(n int)) {
	done := make(chan struct{}, 2)
	pump := func(dst, src tailcat.ConnPacketConn, check bool) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 65535)
		for {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			if check && n > maxPayload {
				oversize(n)
				continue
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
	}
	go pump(game, tunnel, false)
	go pump(tunnel, game, true)
	<-done
	tunnel.Close()
	game.Close()
	<-done
}

func contains(ports []uint16, p uint16) bool {
	for _, x := range ports {
		if x == p {
			return true
		}
	}
	return false
}

// ServeTCP accepts connections on ln and proxies each one over a stream
// opened by dial. It returns when ln is closed or ctx is done.
func ServeTCP(ctx context.Context, ln net.Listener, dial func(context.Context) (net.Conn, error), logf Logf) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var delay time.Duration
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Out of handles, or a connection reset before it was
			// accepted: wait and go on, as net/http does, rather than
			// stop forwarding the port for good.
			delay = min(max(2*delay, 5*time.Millisecond), time.Second)
			logf("tcp %v: accept: %v; trying again in %v", ln.Addr(), err, delay)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil
			}
			continue
		}
		delay = 0
		go func() {
			dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			up, err := dial(dctx)
			cancel()
			if err != nil {
				logf("tcp %v: tunnel dial: %v", ln.Addr(), err)
				c.Close()
				return
			}
			tailcat.ProxyConns(c, up)
		}()
	}
}

// UDPForwarder demultiplexes datagrams arriving on a local UDP socket by
// source address, giving each local sender (each game socket) its own tunnel
// flow, and relays replies back to that sender.
//
// Keeping one flow per sender matters: the host's game server identifies
// peers by source address, so the host side must see a stable, distinct
// source for each local socket.
type UDPForwarder struct {
	Conn *net.UDPConn
	// Dial opens a new datagram flow through the tunnel.
	Dial func(context.Context) (net.Conn, error)
	// IdleTimeout closes flows with no traffic in either direction.
	// Zero means 5 minutes.
	IdleTimeout time.Duration
	Logf        Logf

	mu        sync.Mutex
	flows     map[netip.AddrPort]*udpFlow
	dialFails int       // consecutive tunnel dial failures
	nextDial  time.Time // no new flows before this, after failures

	stats          counters
	oversizeWarned atomic.Bool
}

// Dial backoff after consecutive failures: 250ms, doubling, up to 10s.
const (
	dialBackoffMin = 250 * time.Millisecond
	dialBackoffMax = 10 * time.Second
)

// queueLen bounds datagrams buffered per flow while its tunnel flow is being
// dialed. Beyond that we drop, as any congested UDP path would.
const queueLen = 256

type udpFlow struct {
	src  netip.AddrPort
	in   chan []byte
	last atomic.Int64 // unix nanos of last activity
	done chan struct{}
}

func (f *udpFlow) touch() { f.last.Store(time.Now().UnixNano()) }

// Flows reports the number of active flows.
func (u *UDPForwarder) Flows() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.flows)
}

// Stats returns the forwarder's counters.
func (u *UDPForwarder) Stats() Stats { return u.stats.snapshot(u.Flows()) }

// ResetBackoff ends any dial backoff, so the next packet opens a flow at
// once. Call it when the tunnel is known to work again (the session
// reconnected); otherwise packets would keep being dropped until a backoff
// of up to dialBackoffMax runs out.
func (u *UDPForwarder) ResetBackoff() {
	u.mu.Lock()
	u.dialFails, u.nextDial = 0, time.Time{}
	u.mu.Unlock()
}

// DefaultIdleTimeout is the UDPForwarder idle timeout when none is set.
const DefaultIdleTimeout = 5 * time.Minute

// Serve reads from Conn until it is closed or ctx is done.
func (u *UDPForwarder) Serve(ctx context.Context) error {
	if u.IdleTimeout <= 0 {
		u.IdleTimeout = DefaultIdleTimeout
	}
	stop := context.AfterFunc(ctx, func() { u.Conn.Close() })
	defer stop()

	buf := make([]byte, 65535)
	for {
		n, src, err := u.Conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if n > maxPayload {
			// The tunnel would lose it anyway; drop it here, visibly.
			u.stats.oversize.Add(1)
			if u.oversizeWarned.CompareAndSwap(false, true) {
				u.Logf("udp %v: %s", u.Conn.LocalAddr(), OversizeHint(n))
			}
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		u.mu.Lock()
		u.enqueueLocked(ctx, netip.AddrPortFrom(src.Addr().Unmap(), src.Port()), pkt)
		u.mu.Unlock()
	}
}

// enqueueLocked queues pkt on src's flow, starting one if needed. Enqueueing
// under u.mu pairs with retireFlow, so no packet lands on a flow after it has
// been removed from the map.
func (u *UDPForwarder) enqueueLocked(ctx context.Context, src netip.AddrPort, pkt []byte) {
	f, ok := u.flows[src]
	if !ok {
		if time.Now().Before(u.nextDial) {
			// Recent dials failed; don't start a new one per packet.
			u.stats.backoffDrops.Add(1)
			return
		}
		u.stats.flowsStarted.Add(1)
		f = &udpFlow{src: src, in: make(chan []byte, queueLen), done: make(chan struct{})}
		f.touch()
		if u.flows == nil {
			u.flows = make(map[netip.AddrPort]*udpFlow)
		}
		u.flows[src] = f
		go u.runFlow(ctx, f)
	}
	select {
	case f.in <- pkt:
	default: // queue full; drop
		u.stats.queueDrops.Add(1)
	}
}

// retireFlow removes f from the map. If requeue is set, datagrams still
// queued on f are moved to a fresh flow rather than lost.
func (u *UDPForwarder) retireFlow(ctx context.Context, f *udpFlow, requeue bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.flows[f.src] == f {
		delete(u.flows, f.src)
	}
	for {
		select {
		case pkt := <-f.in:
			switch {
			case ctx.Err() != nil:
				// Shutting down; not a drop worth reporting.
			case requeue:
				u.enqueueLocked(ctx, f.src, pkt)
			default:
				// Queued behind a dial that failed.
				u.stats.dialDrops.Add(1)
			}
		default:
			return
		}
	}
}

func (u *UDPForwarder) runFlow(ctx context.Context, f *udpFlow) {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	c, err := u.Dial(dctx)
	cancel()
	if err != nil {
		u.stats.dialFailures.Add(1)
		u.mu.Lock()
		u.dialFails++
		backoff := min(dialBackoffMin<<min(u.dialFails-1, 10), dialBackoffMax)
		u.nextDial = time.Now().Add(backoff)
		fails := u.dialFails
		u.mu.Unlock()
		if fails == 1 || fails%10 == 0 {
			u.Logf("udp %v: tunnel dial for %v: %v (new flows paused for %v)", u.Conn.LocalAddr(), f.src, err, backoff)
		}
		// Don't requeue: a failing dial would just spin up another.
		u.retireFlow(ctx, f, false)
		return
	}
	u.mu.Lock()
	u.dialFails, u.nextDial = 0, time.Time{}
	u.mu.Unlock()
	// Retire before closing, so packets arriving meanwhile start a new flow.
	defer c.Close()
	defer u.retireFlow(ctx, f, true)

	// Tunnel -> local sender.
	go func() {
		defer close(f.done)
		buf := make([]byte, 65535)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return
			}
			f.touch()
			if _, err := u.Conn.WriteToUDPAddrPort(buf[:n], f.src); err != nil {
				return
			}
			u.stats.received.Add(1)
			u.stats.receivedBytes.Add(uint64(n))
		}
	}()

	// Local sender -> tunnel, plus idle expiry.
	tick := time.NewTicker(max(min(u.IdleTimeout/4, 30*time.Second), 10*time.Millisecond))
	defer tick.Stop()
	for {
		select {
		case pkt := <-f.in:
			f.touch()
			if _, err := c.Write(pkt); err != nil {
				return
			}
			u.stats.sent.Add(1)
			u.stats.sentBytes.Add(uint64(len(pkt)))
		case <-tick.C:
			if time.Since(time.Unix(0, f.last.Load())) > u.IdleTimeout {
				return
			}
		case <-f.done:
			return
		case <-ctx.Done():
			return
		}
	}
}
