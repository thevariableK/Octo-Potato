package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"
)

// Host readiness: before friends arrive, potato tries one TCP connection to
// each shared TCP port on the target, so a host who hasn't started the
// server hears it now rather than from a friend. A port that accepts the
// connection only shows that something listens there, not that it is the
// right app or that the app is ready, so success is never announced as
// readiness. UDP has no connection to try, so UDP ports aren't checked.

const readyTimeout = 2 * time.Second

// readyRecheck is how often ports that failed are tried again.
var readyRecheck = 10 * time.Second

// probeTCP tries one connection to each port on target, all at once. It
// returns the ports that failed, in the order given, with their errors.
func probeTCP(target netip.Addr, ports []uint16, timeout time.Duration) (failed []uint16, errs []error) {
	results := make([]error, len(ports))
	var wg sync.WaitGroup
	for i, p := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := net.DialTimeout("tcp", netip.AddrPortFrom(target, p).String(), timeout)
			if err == nil {
				c.Close()
			}
			results[i] = err
		}()
	}
	wg.Wait()
	for i, err := range results {
		if err != nil {
			failed, errs = append(failed, ports[i]), append(errs, err)
		}
	}
	return failed, errs
}

// dialProblem says briefly why a connection failed.
func dialProblem(err error, timeout time.Duration) string {
	var ne net.Error
	switch {
	case connRefused(err):
		return "connection refused: nothing is listening there"
	case errors.Is(err, os.ErrDeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return fmt.Sprintf("no answer within %v", timeout)
	}
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return oe.Err.Error()
	}
	return err.Error()
}

// checkReady tries each shared TCP port once and logs the ones that failed,
// naming the target and the error. what names the server to start ("your
// server" when no app is known). It returns the ports to keep watching.
func checkReady(logf func(string, ...any), target netip.Addr, ports []uint16, what string) []uint16 {
	failed, errs := probeTCP(target, ports, readyTimeout)
	for i, p := range failed {
		logf("tcp %d: can't connect to %v (%s). Friends can't use this port until %s accepts connections there; potato keeps checking.",
			p, netip.AddrPortFrom(target, p), dialProblem(errs[i], readyTimeout), what)
	}
	return failed
}

// watchReady tries the failed ports again every interval until each accepts
// a connection, and logs when one does. It returns when all have, or when
// ctx ends.
func watchReady(ctx context.Context, logf func(string, ...any), target netip.Addr, ports []uint16, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for len(ports) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		failed, _ := probeTCP(target, ports, readyTimeout)
		if ctx.Err() != nil {
			return
		}
		for _, p := range ports {
			if !slices.Contains(failed, p) {
				logf("tcp %d: %v now accepts connections.", p, netip.AddrPortFrom(target, p))
			}
		}
		ports = failed
	}
}
