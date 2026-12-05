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
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"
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

	// Peer, if set, says which client a tunnel connection comes from
	// (tailcat.Server.PeerKey), and Admit whether that client may still
	// use the service. Each connection and flow is then checked when it
	// opens, counted against the limits below, and closed by ClosePeer
	// when the host kicks its client. tailcat asks about a client only
	// when it first connects, so this is what keeps a kicked client's
	// open connections from carrying on.
	Peer  func(net.Addr) (key.NodePublic, bool)
	Admit func(key.NodePublic) bool
	// Limits bounds what clients hold open; zero fields take the
	// defaults (see DefaultLimits).
	Limits Limits

	oversize       atomic.Uint64
	oversizeWarned atomic.Bool
	refusedTCP     atomic.Uint64
	refusedUDP     atomic.Uint64
	dialFailed     atomic.Int64 // unix seconds of the last dial failure logged

	mu    sync.Mutex
	open  map[key.NodePublic]*peerConns
	total peerConns
}

// Limits bounds the TCP connections and UDP flows one client, and all of
// them together, may hold open on the host. Every flow costs the host a
// socket on an ephemeral port and buffers until it idles out, so without
// a bound one admitted friend could exhaust the host's UDP ports.
type Limits struct {
	TCPPerPeer, TCP int
	UDPPerPeer, UDP int
}

// DefaultLimits are generous for games and media servers: a game uses a
// flow or two per player, and a browser a few dozen connections.
var DefaultLimits = Limits{TCPPerPeer: 256, TCP: 2048, UDPPerPeer: 64, UDP: 1024}

// EffectiveLimits are the limits in force: Limits, with defaults for
// zero fields.
func (h *HostTarget) EffectiveLimits() Limits {
	l, d := h.Limits, DefaultLimits
	if l.TCPPerPeer > 0 {
		d.TCPPerPeer = l.TCPPerPeer
	}
	if l.TCP > 0 {
		d.TCP = l.TCP
	}
	if l.UDPPerPeer > 0 {
		d.UDPPerPeer = l.UDPPerPeer
	}
	if l.UDP > 0 {
		d.UDP = l.UDP
	}
	return d
}

// flowIdleEvict is how long a client's least recently used UDP flow must
// have been quiet for a new flow to replace it at the client's limit.
// Flows otherwise last until the tunnel's idle timeout, which is long, so
// an app that opens a new socket now and then would reach the limit.
var flowIdleEvict = time.Minute

// peerConns are the connections and flows a client has open.
type peerConns struct {
	tcp, udp map[*link]struct{}
}

func (p *peerConns) set(udp bool) map[*link]struct{} {
	if udp {
		if p.udp == nil {
			p.udp = map[*link]struct{}{}
		}
		return p.udp
	}
	if p.tcp == nil {
		p.tcp = map[*link]struct{}{}
	}
	return p.tcp
}

// admit checks a new connection or flow l from remote, and records it
// until release. ok is false if it may not be served: its client is
// unknown or no longer admitted, or it is past a limit. At a client's own
// UDP limit, the client's least recently used flow is closed to make room
// if it has been quiet for flowIdleEvict.
func (h *HostTarget) admit(l *link, remote net.Addr, udp bool) (release func(), ok bool) {
	if h.Peer == nil {
		return func() {}, true
	}
	refuse := func() (func(), bool) {
		if udp {
			h.refusedUDP.Add(1)
		} else {
			h.refusedTCP.Add(1)
		}
		return nil, false
	}
	k, known := h.Peer(remote)
	if !known {
		return refuse()
	}
	lim := h.EffectiveLimits()
	perPeer, all := lim.TCPPerPeer, lim.TCP
	if udp {
		perPeer, all = lim.UDPPerPeer, lim.UDP
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// Asked under h.mu: a kick blocks the client before ClosePeer takes
	// h.mu, so either this sees the block or ClosePeer sees l.
	if h.Admit != nil && !h.Admit(k) {
		return refuse()
	}
	every := h.total.set(udp)
	if len(every) >= all {
		return refuse()
	}
	if h.open == nil {
		h.open = map[key.NodePublic]*peerConns{}
	}
	p := h.open[k]
	if p == nil {
		p = &peerConns{}
		h.open[k] = p
	}
	mine := p.set(udp)
	if len(mine) >= perPeer {
		old := leastRecent(mine)
		if !udp || old == nil || time.Since(old.lastUsed()) < flowIdleEvict {
			return refuse()
		}
		delete(mine, old)
		delete(every, old)
		go old.Close() // not under h.mu
	}
	l.touch()
	mine[l], every[l] = struct{}{}, struct{}{}
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(mine, l)
		delete(every, l)
		if p := h.open[k]; p != nil && len(p.tcp) == 0 && len(p.udp) == 0 {
			delete(h.open, k)
		}
	}, true
}

// leastRecent is the link in links used longest ago.
func leastRecent(links map[*link]struct{}) *link {
	var old *link
	for l := range links {
		if old == nil || l.last.Load() < old.last.Load() {
			old = l
		}
	}
	return old
}

// link is one proxied connection or flow: the tunnel side, then the game
// server side once dialed. Closing it closes both, so neither copy keeps
// the other waiting.
type link struct {
	mu     sync.Mutex
	cs     []io.Closer
	closed bool
	last   atomic.Int64 // unix nanoseconds of the last packet, for flows
}

func newLink(c io.Closer) *link { return &link{cs: []io.Closer{c}} }

func (l *link) touch()              { l.last.Store(time.Now().UnixNano()) }
func (l *link) lastUsed() time.Time { return time.Unix(0, l.last.Load()) }

func (l *link) Close() error {
	l.mu.Lock()
	l.closed = true
	cs := l.cs
	l.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
	return nil
}

// add adds c, or closes it if the link is closed already.
func (l *link) add(c io.Closer) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		c.Close()
		return false
	}
	l.cs = append(l.cs, c)
	return true
}

// ClosePeer closes every connection and flow client k has open, as a kick
// must: the client's tunnel is gone, but the game server would otherwise
// keep its session. It reports whether there were any.
func (h *HostTarget) ClosePeer(k key.NodePublic) bool {
	h.mu.Lock()
	p := h.open[k]
	var ls []*link
	if p != nil {
		for l := range p.tcp {
			ls = append(ls, l)
		}
		for l := range p.udp {
			ls = append(ls, l)
		}
	}
	h.mu.Unlock()
	for _, l := range ls {
		l.Close()
	}
	return len(ls) > 0
}

// CloseUnadmitted closes the connections of every client Admit now
// refuses, as a periodic backstop for ClosePeer.
func (h *HostTarget) CloseUnadmitted() {
	if h.Admit == nil {
		return
	}
	h.mu.Lock()
	var ks []key.NodePublic
	for k := range h.open {
		ks = append(ks, k)
	}
	h.mu.Unlock()
	for _, k := range ks {
		if !h.Admit(k) {
			h.ClosePeer(k)
		}
	}
}

// Refused reports how many TCP connections, and UDP datagrams opening a
// flow, were refused: from a client not admitted, or past a limit. A
// client whose flow is refused tries again with its next datagram, so
// udp counts datagrams, not flows.
func (h *HostTarget) Refused() (tcp, udp uint64) {
	return h.refusedTCP.Load(), h.refusedUDP.Load()
}

// logDialFailure logs a failure to reach the game server, at most once a
// second: a burst of new flows to a stopped server would flood the log.
func (h *HostTarget) logDialFailure(format string, args ...any) {
	now := time.Now().Unix()
	if last := h.dialFailed.Load(); last == now || !h.dialFailed.CompareAndSwap(last, now) {
		return
	}
	h.Logf(format, args...)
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
		l := newLink(c)
		release, ok := h.admit(l, c.RemoteAddr(), false)
		if !ok {
			c.Close()
			return
		}
		defer release()
		up, err := net.DialTimeout("tcp", target, 5*time.Second)
		if err != nil {
			h.logDialFailure("tcp %d: dial %s: %v", port, target, err)
			c.Close()
			return
		}
		if !l.add(up) {
			return // closed meanwhile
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
		l := newLink(c)
		release, ok := h.admit(l, c.RemoteAddr(), true)
		if !ok {
			c.Close()
			return
		}
		defer release()
		up, err := net.DialUDP("udp", nil, target)
		if err != nil {
			h.logDialFailure("udp %d: dial %s: %v", port, target, err)
			c.Close()
			return
		}
		if !l.add(up) {
			return // closed meanwhile
		}
		proxyPackets(c, up, l.touch, func(n int) {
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
// vanishing inside it. used, if set, is called for each datagram.
func proxyPackets(tunnel, game tailcat.ConnPacketConn, used func(), oversize func(n int)) {
	done := make(chan struct{}, 2)
	pump := func(dst, src tailcat.ConnPacketConn, check bool) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 65535)
		for {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			if used != nil {
				used()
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

// maxAcceptFailures is how many Accept errors in a row ServeTCP waits
// out, about a minute's worth, before it gives up.
const maxAcceptFailures = 64

// ServeTCP accepts connections on ln and proxies each one over a stream
// opened by dial. It returns when ln is closed or ctx is done.
func ServeTCP(ctx context.Context, ln net.Listener, dial func(context.Context) (net.Conn, error), logf Logf) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var delay time.Duration
	failures := 0
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			failures++
			if errors.Is(err, net.ErrClosed) || failures > maxAcceptFailures {
				return err
			}
			// Out of handles, say: wait and go on, as net/http does,
			// rather than stop forwarding the port at once. An error
			// that lasts ends it.
			delay = min(max(2*delay, 5*time.Millisecond), time.Second)
			logf("tcp %v: accept: %v; trying again in %v", ln.Addr(), err, delay)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil
			}
			continue
		}
		delay, failures = 0, 0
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
	flowCtx, cancelFlows := context.WithCancel(ctx)
	defer cancelFlows()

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
		u.enqueueLocked(flowCtx, netip.AddrPortFrom(src.Addr().Unmap(), src.Port()), pkt)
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
