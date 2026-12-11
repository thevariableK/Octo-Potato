package main

import (
	"errors"

	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func endpointPorts(endpoints []stream.Endpoint) (tcp, udp string) {
	var tcpPorts, udpPorts []uint16
	for _, ep := range endpoints {
		switch ep.Proto {
		case "tcp":
			tcpPorts = append(tcpPorts, ep.Port)
		case "udp":
			udpPorts = append(udpPorts, ep.Port)
		}
	}
	return joinplan.PortList(tcpPorts), joinplan.PortList(udpPorts)
}

// StartTestHost starts an ephemeral connection-test host without creating or
// altering saved shares, locks, or access state.
func (s *PotatoService) StartTestHost() error {
	return s.startHost(HostOptions{SelfTest: true}, false)
}

// RunSelfTest asks join run run to exercise its forwarded connection-test TCP
// HTTP endpoint and UDP echo socket against the host and emit a stream.TestResult.
func (s *PotatoService) RunSelfTest(run int64) error {
	s.mu.Lock()
	if s.shutDown {
		s.mu.Unlock()
		return errClosing
	}
	if run == 0 || run != s.joinID || s.state.Join.Phase != PhaseReady {
		s.mu.Unlock()
		return errors.New("not forwarding a connection test right now")
	}
	if !s.state.Join.SelfTest {
		s.mu.Unlock()
		return errors.New("this invite is not a connection test")
	}
	if s.state.TestBusy {
		s.mu.Unlock()
		return errors.New("a connection test is already running")
	}
	s.testRun = run
	s.state.TestBusy = true
	s.state.TestError = ""
	// The last result isn't this run's, which may fail without one.
	s.state.Join.TestResult, s.state.Join.TestWarn, s.state.Join.TestMetrics = "", false, nil
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	err := s.sendJoinCommand(run, "test")

	s.mu.Lock()
	if s.testRun == run {
		s.testRun = 0
		s.state.TestBusy = false
		if err != nil && s.joinID == run && s.state.Join.Phase == PhaseReady {
			s.state.TestError = err.Error()
		}
		state = s.snapshotLocked()
		s.mu.Unlock()
		s.emit(state)
		return err
	}
	s.mu.Unlock()
	return err
}
