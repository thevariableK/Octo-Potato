package main

import (
	"fmt"
	"net"
	"net/netip"
)

// reservation holds join's local sockets from startup until the
// forwarders take them over.
type reservation struct {
	tcp   []net.Listener
	udp   []*net.UDPConn
	taken bool
}

// reservePorts binds every requested local port, in order. If any bind
// fails, the ones already bound are released and the error names the
// protocol and port.
func reservePorts(bind netip.Addr, tcp, udp []uint16) (*reservation, error) {
	r := &reservation{}
	for _, p := range tcp {
		ln, err := net.Listen("tcp", netip.AddrPortFrom(bind, p).String())
		if err != nil {
			r.close()
			return nil, fmt.Errorf("TCP port %d on %s is already in use (a local SPT server or another potato?): %w", p, bind, err)
		}
		r.tcp = append(r.tcp, ln)
	}
	for _, p := range udp {
		uc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(bind, p)))
		if err != nil {
			r.close()
			return nil, fmt.Errorf("UDP port %d on %s is already in use (a local game or another potato?): %w", p, bind, err)
		}
		r.udp = append(r.udp, uc)
	}
	return r, nil
}

// take hands the sockets over; after it, closeUnused does nothing.
func (r *reservation) take() ([]net.Listener, []*net.UDPConn) {
	r.taken = true
	return r.tcp, r.udp
}

// closeUnused releases the sockets unless they were taken.
func (r *reservation) closeUnused() {
	if !r.taken {
		r.close()
	}
}

func (r *reservation) close() {
	for _, ln := range r.tcp {
		ln.Close()
	}
	for _, uc := range r.udp {
		uc.Close()
	}
}
