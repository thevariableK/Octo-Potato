package main

import (
	"fmt"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// reservation holds join's local sockets from startup until the
// forwarders take them over. Until then it turns traffic away: an early
// TCP connection (say, a launcher still pointed at potato from last time)
// is closed at once instead of hanging in the accept queue, and early UDP
// is discarded rather than delivered stale once the tunnel is up.
type reservation struct {
	tcp   []net.Listener
	udp   []*net.UDPConn
	taken bool

	stop    chan struct{}
	wg      sync.WaitGroup
	refused sync.Once
}

// reservePorts binds every requested local port, in order, and starts
// turning traffic away. If any bind fails, the ones already bound are
// released and the error names the protocol and port.
func reservePorts(bind netip.Addr, tcp, udp []uint16) (*reservation, error) {
	r := &reservation{stop: make(chan struct{})}
	for _, p := range tcp {
		ln, err := net.Listen("tcp", netip.AddrPortFrom(bind, p).String())
		if err != nil {
			r.close()
			return nil, bindError("TCP", p, bind, err)
		}
		r.tcp = append(r.tcp, ln)
	}
	for _, p := range udp {
		uc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(bind, p)))
		if err != nil {
			r.close()
			return nil, bindError("UDP", p, bind, err)
		}
		r.udp = append(r.udp, uc)
	}
	r.refuse()
	return r, nil
}

func bindError(proto string, p uint16, bind netip.Addr, err error) error {
	details := stream.LocalPort{Proto: strings.ToLower(proto), Port: p, Bind: bind.String()}
	if addrInUse(err) {
		who := "a local server or another potato?"
		if proto == "UDP" {
			who = "a local game or server, or another potato?"
		}
		return &codedError{Code: "port-busy", Err: err, Details: details, Msg: fmt.Sprintf("%s port %d on %s is already in use (%s): %v", proto, p, bind, who, err)}
	}
	return &codedError{Code: "port-unavailable", Err: err, Details: details, Msg: fmt.Sprintf("can't listen on %s port %d on %s: %v", proto, p, bind, err)}
}

func (r *reservation) noteRefused() {
	r.refused.Do(func() {
		log.Printf("the game tried to connect before the host let you in; turned away until the tunnel is up")
	})
}

func (r *reservation) refuse() {
	for _, ln := range r.tcp {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			for {
				c, err := ln.Accept()
				if err != nil {
					return // deadline from take, or closed
				}
				c.Close()
				r.noteRefused()
			}
		}()
	}
	for _, uc := range r.udp {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			buf := make([]byte, 65535)
			for {
				if _, _, err := uc.ReadFrom(buf); err != nil {
					return
				}
				r.noteRefused()
			}
		}()
	}
}

// take stops turning traffic away and hands the sockets over; after it,
// closeUnused does nothing.
func (r *reservation) take() ([]net.Listener, []*net.UDPConn) {
	r.taken = true
	past := time.Unix(1, 0)
	for _, ln := range r.tcp {
		if d, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
			d.SetDeadline(past)
		}
	}
	for _, uc := range r.udp {
		uc.SetReadDeadline(past)
	}
	r.wg.Wait()
	for _, ln := range r.tcp {
		if d, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
			d.SetDeadline(time.Time{})
		}
	}
	for _, uc := range r.udp {
		uc.SetReadDeadline(time.Time{})
	}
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
	r.wg.Wait()
}
