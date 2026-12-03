package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/apps"
)

// recordVersion is the service record schema this build writes. A newer
// one comes from a later potato and isn't guessed at.
const recordVersion = 1

// appCustom is the app ID of a share whose ports were set by hand.
const appCustom = apps.Custom

// endpoint is one protocol/port pair a share forwards.
type endpoint struct {
	Proto string `json:"proto"` // "tcp" or "udp"
	Port  uint16 `json:"port"`
}

func (e endpoint) String() string { return e.Proto + " " + strconv.Itoa(int(e.Port)) }

// serviceRecord is what a host shares: saved next to its identity so a
// restart can repeat it (named shares) or notice a change (legacy paths).
type serviceRecord struct {
	Version int        `json:"version"`
	App     string     `json:"app"`
	Target  netip.Addr `json:"target"`
	// Ports keeps the order the host gave: TCP ports, then UDP ports.
	Ports []endpoint `json:"ports"`
	// Primary is the TCP port a game's launcher connects to (the invite's
	// backend), if any.
	Primary *endpoint `json:"primary,omitempty"`
	// LastInvite holds the ports of the last invite the host was shown,
	// while they differ from Ports: friends still hold that one.
	LastInvite *invitePorts `json:"last_invite,omitempty"`
}

func newRecord(app string, target netip.Addr, tcp, udp []uint16, backend uint16) serviceRecord {
	r := serviceRecord{Version: recordVersion, App: app, Target: target}
	for _, p := range tcp {
		r.Ports = append(r.Ports, endpoint{"tcp", p})
	}
	for _, p := range udp {
		r.Ports = append(r.Ports, endpoint{"udp", p})
	}
	if backend != 0 {
		r.Primary = &endpoint{"tcp", backend}
	}
	return r
}

func (r serviceRecord) ports(proto string) []uint16 {
	var out []uint16
	for _, e := range r.Ports {
		if e.Proto == proto {
			out = append(out, e.Port)
		}
	}
	return out
}

func (r serviceRecord) backend() uint16 {
	if r.Primary == nil {
		return 0
	}
	return r.Primary.Port
}

// portList is the record's ports for people: "tcp 6969, udp 25565".
func (r serviceRecord) portList() string {
	s := make([]string, len(r.Ports))
	for i, e := range r.Ports {
		s[i] = e.String()
	}
	return strings.Join(s, ", ")
}

func (r serviceRecord) equal(o serviceRecord) bool {
	return r.Version == o.Version && r.App == o.App && r.Target == o.Target &&
		slices.Equal(r.Ports, o.Ports) && r.backend() == o.backend()
}

func (r serviceRecord) validate() error {
	switch {
	case r.Version < 1:
		return errors.New("it has no schema version")
	case r.Version > recordVersion:
		return fmt.Errorf("%w (schema %d; this potato understands up to %d)", errRecordTooNew, r.Version, recordVersion)
	case r.App == "":
		return errors.New("it names no app")
	case r.App != appCustom && !apps.ValidID(r.App):
		return fmt.Errorf("it names an invalid app %q", r.App)
	case !r.Target.IsValid():
		return errors.New("it has no valid target address")
	case len(r.Ports) == 0:
		return errors.New("it lists no ports")
	}
	if err := checkTarget(r.Target); err != nil {
		return err
	}
	seen := map[endpoint]bool{}
	for _, e := range r.Ports {
		if (e.Proto != "tcp" && e.Proto != "udp") || e.Port == 0 {
			return fmt.Errorf("it lists an invalid port %q", e)
		}
		if seen[e] {
			return fmt.Errorf("it lists %s twice", e)
		}
		seen[e] = true
	}
	if p := r.Primary; p != nil && (p.Proto != "tcp" || !seen[*p]) {
		return fmt.Errorf("its primary endpoint %s isn't one of its TCP ports", p)
	}
	return nil
}

var errRecordTooNew = errors.New("it was written by a newer potato")

// readRecord loads the service record at path. A missing file is returned
// as an os.ErrNotExist error. A damaged or newer record is an error with a
// stable code: the operator decides what to do, potato doesn't guess.
func readRecord(path string) (serviceRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return serviceRecord{}, err
		}
		return serviceRecord{}, fmt.Errorf("reading %s: %w", path, err)
	}
	var r serviceRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return serviceRecord{}, recordErr(path, err)
	}
	if err := r.validate(); err != nil {
		return serviceRecord{}, recordErr(path, err)
	}
	return r, nil
}

func recordErr(path string, err error) error {
	if errors.Is(err, errRecordTooNew) {
		return &codedError{Code: "record-too-new", Msg: fmt.Sprintf(
			"%s %v. Use that potato for this share, or delete the file to have this one record the share again", path, err)}
	}
	return &codedError{Code: "record-invalid", Msg: fmt.Sprintf(
		"%s is damaged (%v). Fix it, or delete it: potato then records the share again from this start's settings, and asks before reaching approved friends with anything new", path, err)}
}

// saveRecord writes a service record; tests replace it to fail.
var saveRecord = func(path string, r serviceRecord) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// codedError is an error with a stable code the companion app and scripts
// can match on; the message is for people and may change.
type codedError struct {
	Code string
	Msg  string
	// Err, if set, is the cause, for errors.Is.
	Err error
	// Details, if set, describes the refusal for programs (see
	// audienceDetails).
	Details any
}

func (e *codedError) Error() string { return e.Msg + " [" + e.Code + "]" }
func (e *codedError) Unwrap() error { return e.Err }

// errorCode returns err's stable code, or "".
func errorCode(err error) string {
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// audienceChange describes what a start adds to an existing audience:
// friends approved for one service shouldn't silently get access to
// another address or to more ports.
type audienceChange struct {
	targetFrom, targetTo netip.Addr // set when the target moved
	added                []endpoint
}

func (c audienceChange) any() bool { return c.targetTo.IsValid() || len(c.added) > 0 }

func (c audienceChange) String() string {
	var s []string
	if c.targetTo.IsValid() {
		s = append(s, fmt.Sprintf("forward to %v instead of %v", c.targetTo, c.targetFrom))
	}
	if len(c.added) > 0 {
		a := make([]string, len(c.added))
		for i, e := range c.added {
			a[i] = e.String()
		}
		s = append(s, "add "+strings.Join(a, ", "))
	}
	return strings.Join(s, " and ")
}

// compareRecords returns what next adds over prev. Narrowing the ports or
// moving the primary endpoint adds nothing.
func compareRecords(prev, next serviceRecord) audienceChange {
	var c audienceChange
	if prev.Target != next.Target {
		c.targetFrom, c.targetTo = prev.Target, next.Target
	}
	for _, e := range next.Ports {
		if !slices.Contains(prev.Ports, e) {
			c.added = append(c.added, e)
		}
	}
	return c
}

// invitePorts is the part of a record an invite carries.
type invitePorts struct {
	Ports   []endpoint `json:"ports"`
	Primary *endpoint  `json:"primary,omitempty"`
}

func (r serviceRecord) invitePorts() *invitePorts {
	return &invitePorts{Ports: slices.Clone(r.Ports), Primary: r.Primary}
}

func (p *invitePorts) equal(o *invitePorts) bool {
	if p == nil || o == nil {
		return p == o
	}
	var pp, op endpoint
	if p.Primary != nil {
		pp = *p.Primary
	}
	if o.Primary != nil {
		op = *o.Primary
	}
	return slices.Equal(p.Ports, o.Ports) && pp == op
}
