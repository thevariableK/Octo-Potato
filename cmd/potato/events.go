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
	"time"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
)

// The event stream: with `potato host -events json`, stdout carries one
// JSON object per line for the companion, and everything meant for people
// goes to stderr. Each object has a "type". The first is hello and the
// last is stopped; hosting comes before any guests or port event. The
// invite is private, so only the hosting event carries it: the people's
// banner on stderr leaves it out, because the companion copies stderr into
// its visible log. Stdout must therefore never be logged. Closing stdin
// stops the host cleanly in this mode.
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

// helloEvent opens the stream: the reader checks it as it checked
// `potato version -json` before starting this process.
type helloEvent struct {
	Type    string `json:"type"` // "hello"
	Schema  int    `json:"schema"`
	Build   string `json:"build"`
	Catalog string `json:"catalog"`
}

func newHello() helloEvent {
	return helloEvent{Type: "hello", Schema: eventSchema, Build: buildVersion(), Catalog: apps.Revision()}
}

// hostingEvent says the share is up, with what friends need. Its app,
// target, ports and primary have the shape `potato shares -json` and an
// audience-change refusal's details use.
type hostingEvent struct {
	Type string `json:"type"` // "hosting"
	// Share is the saved share's name; "" for the default identity or a
	// scripted -key-file.
	Share string `json:"share"`
	shareRecordInfo
	HostID string `json:"hostId"`
	// Invite is the private invite. Keep it out of logs.
	Invite string `json:"invite"`
	// Open is -open: anyone holding the invite gets in.
	Open bool `json:"open"`
	// Lasting says the invite survives restarts (there is a key file).
	Lasting bool `json:"lasting"`
	// Resend says the ports changed since friends got their invite, so
	// they need this one.
	Resend bool `json:"resend"`
}

// guestsEvent is the whole guest list, sent after hosting and after each
// change: a reader never has to apply differences. A friend whose request
// the rate limit kept from being announced appears in the next snapshot,
// at the latest within 30 seconds.
type guestsEvent struct {
	Type   string      `json:"type"` // "guests"
	Open   bool        `json:"open"`
	Guests []guestInfo `json:"guests"`
}

type guestInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Status is pending, allowed or blocked, or open for someone -open let
	// in for this run only.
	Status string    `json:"status"`
	Since  time.Time `json:"since"`
}

func newGuests(store *access.Store) guestsEvent {
	ev := guestsEvent{Type: "guests", Open: store.Open, Guests: []guestInfo{}}
	for _, e := range store.List() {
		st := e.Status.String()
		if e.Transient {
			st = "open"
		}
		ev.Guests = append(ev.Guests, guestInfo{ID: access.ID(e.Key), Name: e.Name, Status: st, Since: e.Since.UTC()})
	}
	return ev
}

// portEvent reports a shared TCP port's check (see ready.go): whether
// something accepts connections there, which isn't proof the app is ready.
// Each port is reported once at the start and again when a failing one
// starts accepting; a port that later stops isn't noticed.
type portEvent struct {
	Type      string `json:"type"` // "port"
	Proto     string `json:"proto"`
	Port      uint16 `json:"port"`
	Address   string `json:"address"`
	Accepting bool   `json:"accepting"`
	// Problem says why not, when not accepting.
	Problem string `json:"problem,omitempty"`
}

func newPort(target netip.Addr, port uint16, problem string) portEvent {
	return portEvent{Type: "port", Proto: "tcp", Port: port, Address: netip.AddrPortFrom(target, port).String(),
		Accepting: problem == "", Problem: problem}
}

// stoppedEvent ends the stream. Error is null when the host was stopped,
// and otherwise why it ended, refusals before hosting included. Invalid
// flags are reported before hello: the stream is empty and the exit code
// nonzero.
type stoppedEvent struct {
	Type  string      `json:"type"` // "stopped"
	Error *eventError `json:"error"`
}

// eventError is an error for programs: Code is stable (empty when the
// error has none: show Message), Message is for people, and Details, for
// some codes, describes the refusal (audience-change: see audienceDetails).
type eventError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func newStopped(err error) stoppedEvent {
	ev := stoppedEvent{Type: "stopped"}
	if err == nil {
		return ev
	}
	ev.Error = &eventError{Message: err.Error()}
	var ce *codedError
	if errors.As(err, &ce) {
		// The code has its own field: drop the copy Error() appends,
		// wherever the error was wrapped.
		ev.Error.Code, ev.Error.Details = ce.Code, ce.Details
		ev.Error.Message = strings.Replace(err.Error(), ce.Error(), ce.Msg, 1)
	}
	return ev
}
