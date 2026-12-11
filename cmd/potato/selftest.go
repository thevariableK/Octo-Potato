package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"sync"
	"time"

	"tailscale.com/tailcfg"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/selftest"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

const (
	codeTestUnavailable = "test-unavailable"
	codeTestRunning     = "test-running"
)

// testRelayRegion pins `potato host -selftest` to an in-process DERP relay in
// tests; nil in normal builds so tailcat picks its default relay.
var testRelayRegion *tailcfg.DERPRegion

// prepareSelfTestHost starts potato's built-in loopback HTTP + UDP test target
// and returns an ephemeral, lock-free hostSetup for it. Nothing is written to
// the host's config folder. Friends need approving as on any share, unless
// open says otherwise; approvals last until potato exits.
func prepareSelfTestHost(open bool, set map[string]bool) (*hostSetup, *selftest.Server, error) {
	for _, conflict := range []string{
		"share", "app", "tcp", "udp", "target", "backend",
		"key-file", "friends", "new", "restore", "keep-guests", "create-only",
	} {
		if set[conflict] {
			return nil, nil, fmt.Errorf("-selftest cannot be combined with -%s", conflict)
		}
	}
	srv, err := selftest.StartServer()
	if err != nil {
		return nil, nil, err
	}
	srv.SetOnActivity(func(kind string) {
		log.Printf("connection test: received %s check from a friend", kind)
	})
	store, err := access.Load("", open, nil)
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	lo := netip.MustParseAddr("127.0.0.1")
	hs := &hostSetup{
		rec:   newRecord(apps.SelfTest, lo, []uint16{srv.TCPPort()}, []uint16{srv.UDPPort()}, srv.TCPPort()),
		store: store,
		tag:   apps.SelfTest,
	}
	if testRelayRegion != nil {
		hs.keys.Region = testRelayRegion
	}
	return hs, srv, nil
}

// joinTester runs the built-in TCP/HTTP + UDP probe through a connection-test
// join once its ports are forwarding.
type joinTester struct {
	ev *events

	mu      sync.Mutex
	ctx     context.Context
	enabled bool
	ready   bool
	running bool
	closed  bool
	tcpAddr netip.AddrPort
	udpAddr netip.AddrPort
}

func (t *joinTester) setEnabled(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.enabled = on
}

func (t *joinTester) setReady(ctx context.Context, tcpAddr, udpAddr netip.AddrPort) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ctx = ctx
	t.tcpAddr = tcpAddr
	t.udpAddr = udpAddr
	t.ready = true
}

func (t *joinTester) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
}

// run executes the connection-test probe, emits a stream.TestResult event
// before returning, and returns a command answer.
func (t *joinTester) run() answer {
	t.mu.Lock()
	switch {
	case t.closed:
		t.mu.Unlock()
		return answer{err: errors.New("potato is stopping"), code: codeStopping}
	case !t.enabled:
		t.mu.Unlock()
		return answer{err: errors.New("this invite isn't for a connection test"), code: codeTestUnavailable}
	case !t.ready:
		t.mu.Unlock()
		return answer{err: errors.New("the ports aren't forwarding yet"), code: codeNotReady}
	case t.running:
		t.mu.Unlock()
		return answer{err: errors.New("a connection test is already running"), code: codeTestRunning}
	}
	t.running = true
	baseCtx := t.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	tcpAddr, udpAddr := t.tcpAddr, t.udpAddr
	t.mu.Unlock()

	defer func() {
		t.mu.Lock()
		t.running = false
		t.mu.Unlock()
	}()

	pctx, cancel := context.WithTimeout(baseCtx, 10*time.Second)
	res := selftest.RunProbe(pctx, tcpAddr, udpAddr)
	cancel()
	if baseCtx.Err() != nil {
		// Cut short by join ending: that says nothing about the tunnel.
		return answer{err: errors.New("potato is stopping"), code: codeStopping}
	}

	summary := res.Summary()
	t.ev.emit(stream.TestResult{
		Type:        stream.TypeTest,
		TCPOK:       res.TCPOK,
		TCPMs:       res.TCPMs,
		TCPError:    res.TCPError,
		UDPSent:     res.UDPSent,
		UDPReceived: res.UDPReceived,
		UDPBigOK:    res.UDPBigOK,
		UDPAvgMs:    res.UDPAvgMs,
		UDPJitterMs: res.UDPJitterMs,
		UDPError:    res.UDPError,
		Summary:     summary,
		OK:          res.OK(),
	})
	return answer{text: "connection test: " + summary}
}
