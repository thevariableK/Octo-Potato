package forward

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Stats counts what a UDPForwarder did. Loss on a game tunnel otherwise
// shows up only as rubber-banding or desync, so every drop is counted.
type Stats struct {
	// Datagrams and bytes carried, local sender -> tunnel (Sent) and
	// tunnel -> local sender (Received).
	Sent, Received           uint64
	SentBytes, ReceivedBytes uint64

	// Oversize datagrams were dropped because they exceed
	// tailcat.MaxUDPPayload: the tunnel never delivers them.
	Oversize uint64
	// QueueDrops were dropped because a flow's queue was full (its tunnel
	// flow was still being set up, or the tunnel was slower than the game).
	QueueDrops uint64
	// BackoffDrops were dropped while new flows were paused after tunnel
	// dials kept failing.
	BackoffDrops uint64
	// DialDrops were queued behind a tunnel dial that then failed.
	DialDrops uint64
	// DialFailures counts tunnel flows that couldn't be opened.
	DialFailures uint64
	// FlowsStarted counts tunnel flows opened; Flows is how many are open.
	FlowsStarted uint64
	Flows        int
}

// Dropped is the total number of datagrams dropped.
func (s Stats) Dropped() uint64 { return s.Oversize + s.QueueDrops + s.BackoffDrops + s.DialDrops }

// Sub returns the change from earlier to s (Flows is s's).
func (s Stats) Sub(earlier Stats) Stats {
	return Stats{
		Sent:          s.Sent - earlier.Sent,
		Received:      s.Received - earlier.Received,
		SentBytes:     s.SentBytes - earlier.SentBytes,
		ReceivedBytes: s.ReceivedBytes - earlier.ReceivedBytes,
		Oversize:      s.Oversize - earlier.Oversize,
		QueueDrops:    s.QueueDrops - earlier.QueueDrops,
		BackoffDrops:  s.BackoffDrops - earlier.BackoffDrops,
		DialDrops:     s.DialDrops - earlier.DialDrops,
		DialFailures:  s.DialFailures - earlier.DialFailures,
		FlowsStarted:  s.FlowsStarted - earlier.FlowsStarted,
		Flows:         s.Flows,
	}
}

// Problems reports whether anything went wrong.
func (s Stats) Problems() bool { return s.Dropped() > 0 || s.DialFailures > 0 }

func (s Stats) String() string {
	parts := []string{
		fmt.Sprintf("%d flows", s.Flows),
		fmt.Sprintf("sent %d, received %d", s.Sent, s.Received),
	}
	if d := s.Dropped(); d > 0 {
		var why []string
		for _, c := range []struct {
			n    uint64
			name string
		}{{s.Oversize, "too big"}, {s.QueueDrops, "queue full"}, {s.DialDrops + s.BackoffDrops, "tunnel unavailable"}} {
			if c.n > 0 {
				why = append(why, fmt.Sprintf("%d %s", c.n, c.name))
			}
		}
		parts = append(parts, fmt.Sprintf("dropped %d (%s)", d, strings.Join(why, ", ")))
	}
	if s.DialFailures > 0 {
		parts = append(parts, fmt.Sprintf("%d tunnel dial failures", s.DialFailures))
	}
	return strings.Join(parts, "; ")
}

type counters struct {
	sent, received, sentBytes, receivedBytes         atomic.Uint64
	oversize, queueDrops, backoffDrops, dialFailures atomic.Uint64
	dialDrops                                        atomic.Uint64
	flowsStarted                                     atomic.Uint64
}

func (c *counters) snapshot(flows int) Stats {
	return Stats{
		Sent:          c.sent.Load(),
		Received:      c.received.Load(),
		SentBytes:     c.sentBytes.Load(),
		ReceivedBytes: c.receivedBytes.Load(),
		Oversize:      c.oversize.Load(),
		QueueDrops:    c.queueDrops.Load(),
		BackoffDrops:  c.backoffDrops.Load(),
		DialDrops:     c.dialDrops.Load(),
		DialFailures:  c.dialFailures.Load(),
		FlowsStarted:  c.flowsStarted.Load(),
		Flows:         flows,
	}
}

// OversizeHint explains a too-big datagram to a player.
func OversizeHint(n int) string {
	return fmt.Sprintf("dropped a %d-byte UDP packet: the tunnel carries at most %d bytes per packet. "+
		"Fika's default packet size (1024) fits, so the game's packet size (MTU) was probably raised; lower it",
		n, maxPayload)
}
