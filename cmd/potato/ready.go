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

// readyTimeout bounds each connection attempt. Windows retries a refused
// connection to a non-loopback address for about 2 seconds before reporting
// it, so a shorter limit would call "nothing is listening" on a LAN target
// "no answer". A refusal or success ends the attempt early.
const readyTimeout = 5 * time.Second

// readyRecheck is how often ports that failed are tried again.
var readyRecheck = 10 * time.Second

// probeTCP tries one connection to each port on target, all at once. It
// returns the ports that failed, in the order given, with their errors.
// Ending ctx abandons the attempts.
func probeTCP(ctx context.Context, target netip.Addr, ports []uint16, timeout time.Duration) (failed []uint16, errs []error) {
	results := make([]error, len(ports))
	d := net.Dialer{Timeout: timeout}
	var wg sync.WaitGroup
	for i, p := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := d.DialContext(ctx, "tcp", netip.AddrPortFrom(target, p).String())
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
	// Report the OS's reason without Go's "dial tcp ...:" and "connectex:"
	// wrappers; the caller names the address itself.
	var se *os.SyscallError
	if errors.As(err, &se) && se.Err != nil {
		return se.Err.Error()
	}
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return oe.Err.Error()
	}
	return err.Error()
}

// portReport receives each port's check: problem is "" when the port
// accepts connections, and otherwise says why not.
type portReport func(port uint16, problem string)

// checkReady tries each shared TCP port once and logs the ones that failed,
// naming the target and the error. what names the server to start ("your
// server" when no app is known). report, if set, gets every port's result.
// It returns the ports to keep watching, or none once ctx has ended.
func checkReady(ctx context.Context, logf func(string, ...any), report portReport, target netip.Addr, ports []uint16, what string) []uint16 {
	failed, errs := probeTCP(ctx, target, ports, readyTimeout)
	if ctx.Err() != nil {
		return nil
	}
	if report != nil {
		for _, p := range ports {
			problem := ""
			if i := slices.Index(failed, p); i >= 0 {
				problem = dialProblem(errs[i], readyTimeout)
			}
			report(p, problem)
		}
	}
	for i, p := range failed {
		logf("tcp %d: can't connect to %v (%s). Friends can't use this port until %s accepts connections there; potato keeps checking.",
			p, netip.AddrPortFrom(target, p), dialProblem(errs[i], readyTimeout), what)
	}
	return failed
}

// watchReady tries the failed ports again every interval until each accepts
// a connection, and logs (and reports, if report is set) when one does. It
// returns when all have, or when ctx ends.
func watchReady(ctx context.Context, logf func(string, ...any), report portReport, target netip.Addr, ports []uint16, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for len(ports) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		failed, _ := probeTCP(ctx, target, ports, readyTimeout)
		if ctx.Err() != nil {
			return
		}
		for _, p := range ports {
			if !slices.Contains(failed, p) {
				logf("tcp %d: %v now accepts connections.", p, netip.AddrPortFrom(target, p))
				if report != nil {
					report(p, "")
				}
			}
		}
		ports = failed
	}
}
