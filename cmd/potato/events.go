package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"strings"
	"sync"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/session"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// The event stream: with `potato host -events json` or `potato join
// -events json`, stdout carries one JSON object per line for the
// companion, and everything meant for people goes to stderr. Each object
// has a "type". The first is hello and the last is stopped. A host sends
// hosting before any guests or port event; a join sends joining, then
// waiting (if the host doesn't answer at once), connection events and
// forwarding. The
// invite is private, so only the hosting event carries it: the people's
// banner on stderr leaves it out, because the companion copies stderr into
// its visible log. Stdout must therefore never be logged. Closing stdin
// stops the host or join cleanly in this mode, so a reader must give it a
// pipe and keep it open: the null device stops it at once.
//
// eventSchema (version.go) is the stream's version. It changes when an
// event or field is removed or redefined; new events and fields can appear
// within a version, and readers ignore what they don't know.

// eventsMode parses -events: "" (people's output only) or "json".
func eventsMode(v string) (bool, error) {
	switch v {
	case "":
		return false, nil
	case "json":
		return true, nil
	}
	return false, fmt.Errorf("-events %q: the only format is json", v)
}

// events writes the stream. A nil *events writes nothing, so callers emit
// unconditionally. It is safe for concurrent use.
type events struct {
	mu      sync.Mutex
	w       io.Writer
	err     error // the first write error; later events are dropped
	stopped bool  // stopped was sent; later events are dropped
}

func newEvents(w io.Writer) *events { return &events{w: w} }

// emit writes one event. A write error (the reader went away) drops this
// and every later event, once logged: the host itself keeps running.
//
// The write happens under a lock, on whichever goroutine reports the
// change, so a reader that stops reading without closing stdout stalls the
// host, as an unread stderr would.
func (e *events) emit(ev any) { e.write(ev, false) }

// stop sends the stopped event for err, which ends the stream: goroutines
// still finishing (a friend's handshake, a console command) can't add to
// it afterwards.
func (e *events) stop(err error) { e.write(newStopped(err), true) }

func (e *events) write(ev any, last bool) {
	if e == nil {
		return
	}
	b, err := json.Marshal(ev)
	if err != nil {
		log.Printf("event stream: %v", err)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil || e.stopped {
		return
	}
	e.stopped = last
	if _, e.err = e.w.Write(append(b, '\n')); e.err != nil {
		log.Printf("event stream stopped: %v", e.err)
	}
}

// The events, from internal/stream: the CLI writes them and the
// companion reads them with stream.Decode.
type (
	helloEvent      = stream.Hello
	hostingEvent    = stream.Hosting
	guestsEvent     = stream.Guests
	guestInfo       = stream.Guest
	portEvent       = stream.Port
	joiningEvent    = stream.Joining
	waitingEvent    = stream.Waiting
	connectionEvent = stream.Connection
	forwardingEvent = stream.Forwarding
	localAddress    = stream.LocalAddress
	stoppedEvent    = stream.Stopped
	eventError      = stream.Error
)

func newHello() helloEvent {
	return helloEvent{Type: stream.TypeHello, Schema: eventSchema, Build: buildVersion(), Catalog: apps.Revision()}
}

// newHosting describes the running share; its app, target, ports and
// primary are the service record's, as `potato shares -json` gives them.
func newHosting(share string, rec serviceRecord) hostingEvent {
	info := recordInfo(rec)
	return hostingEvent{Type: stream.TypeHosting, Share: share, App: info.App, Target: info.Target, Ports: info.Ports, Primary: info.Primary}
}

func newGuests(store *access.Store) guestsEvent {
	ev := guestsEvent{Type: stream.TypeGuests, Open: store.Open, Guests: []guestInfo{}}
	for _, e := range store.List() {
		st := e.Status.String()
		if e.Transient {
			st = stream.GuestOpen
		}
		ev.Guests = append(ev.Guests, guestInfo{ID: access.ID(e.Key), Name: e.Name, Status: st, Since: e.Since.UTC()})
	}
	return ev
}

func newPort(target netip.Addr, port uint16, problem string) portEvent {
	return portEvent{Type: stream.TypePort, Proto: "tcp", Port: port, Address: netip.AddrPortFrom(target, port).String(),
		Accepting: problem == "", Problem: problem}
}

// endpoints lists tcp then udp ports, as [] when there are none.
func endpoints(tcp, udp []uint16) []endpoint {
	eps := []endpoint{}
	for _, p := range tcp {
		eps = append(eps, endpoint{Proto: "tcp", Port: p})
	}
	for _, p := range udp {
		eps = append(eps, endpoint{Proto: "udp", Port: p})
	}
	return eps
}

// newConnection reports a session state change. The session's state names
// are the stream's (see TestConnectionStates).
func newConnection(st session.Status) connectionEvent {
	ev := connectionEvent{Type: stream.TypeConnection, State: st.State.String(), Reconnects: st.Reconnects}
	if st.State == session.Relayed || st.State == session.Direct {
		ev.Path, ev.LatencyMs = st.Path, st.Latency.Milliseconds()
	}
	return ev
}

// newForwarding lists the local addresses; show is the address to give
// apps (the bind address, or loopback for a wildcard bind).
func newForwarding(show netip.Addr, tcp, udp []uint16) forwardingEvent {
	ev := forwardingEvent{Type: stream.TypeForwarding, Addresses: []localAddress{}}
	for _, e := range endpoints(tcp, udp) {
		ev.Addresses = append(ev.Addresses, localAddress{Proto: e.Proto, Port: e.Port, Address: netip.AddrPortFrom(show, e.Port).String()})
	}
	return ev
}

func newAck(id string, a answer) stream.Ack {
	ack := stream.Ack{Type: stream.TypeAck, ID: id, Friend: a.friend}
	if a.err != nil {
		ack.Error = &stream.Error{Code: a.code, Message: a.err.Error()}
		return ack
	}
	ack.Message, ack.Warning = a.text, a.warning
	return ack
}

func newStopped(err error) stoppedEvent {
	ev := stoppedEvent{Type: stream.TypeStopped}
	if err == nil {
		return ev
	}
	ev.Error = &eventError{Message: err.Error()}
	var ce *codedError
	if errors.As(err, &ce) {
		// The code has its own field: drop the copy Error() appends,
		// wherever the error was wrapped.
		ev.Error.Code = ce.Code
		ev.Error.Message = strings.Replace(err.Error(), ce.Error(), ce.Msg, 1)
		if ce.Details != nil {
			if b, err := json.Marshal(ce.Details); err == nil {
				ev.Error.Details = b
			} else {
				log.Printf("event stream: refusal details: %v", err)
			}
		}
	}
	return ev
}
