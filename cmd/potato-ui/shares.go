package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// ShareStore lists the CLI's saved shares and changes them. The list, and
// what potato says while changing them, hold paths into the user's home
// folder: all of it is captured, never copied to the visible log.
type ShareStore interface {
	Shares(ctx context.Context) (lists.Shares, error)
	// RemoveShare deletes a stopped share: its identity, so its invites
	// stop working for good, and its guest list.
	RemoveShare(ctx context.Context, name string) error
	// AdoptShare moves the default identity into a new share, or finishes
	// or undoes an interrupted move into it. It returns potato's report.
	AdoptShare(ctx context.Context, name string) (string, error)
}

// listTimeout bounds `potato shares -json`, and changeTimeout a change;
// maxListOutput bounds what is read of either.
const (
	listTimeout   = 10 * time.Second
	changeTimeout = 30 * time.Second
	maxListOutput = 1 << 20
)

// cliError is a capture-only command's failure: Code is potato's stable
// code, if any, and Message its own words, which may name files.
type cliError struct {
	What, Code, Message string
}

func (e *cliError) Error() string { return "couldn't " + e.What + ": " + e.Message }

// capture runs potato with args after the compatibility check and returns
// its stdout. what says what it does, for errors.
func (r *CLIProcessRunner) capture(ctx context.Context, what string, timeout time.Duration, args ...string) ([]byte, error) {
	if err := r.compat.ensure(ctx, r.Path, r.prefix); err != nil {
		return nil, err
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := cliCommand(qctx, r.Path, append(append([]string(nil), r.prefix...), args...)...)
	out, errOut := &cappedBuffer{max: maxListOutput}, &cappedBuffer{}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	name := filepath.Base(r.Path)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case qctx.Err() != nil:
		return nil, &cliError{What: what, Message: fmt.Sprintf("%s didn't answer within %v", name, timeout)}
	case runErr != nil:
		code, msg := potatoError(errOut.buf.Bytes())
		if msg == "" {
			msg = fmt.Sprintf("%s failed (%v)", name, runErr)
		}
		return nil, &cliError{What: what, Code: code, Message: msg}
	}
	return out.buf.Bytes(), nil
}

// logTime and errorCode match potato's last stderr line: its log time,
// then the error, which ends with " [code]" when it has one.
var (
	logTime   = regexp.MustCompile(`^\d{2}:\d{2}:\d{2} `)
	errorCode = regexp.MustCompile(` \[([a-z0-9-]+)\]$`)
)

// potatoError reads why potato failed from its stderr: the last line.
func potatoError(stderr []byte) (code, msg string) {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	msg = logTime.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), "")
	if m := errorCode.FindStringSubmatch(msg); m != nil {
		code, msg = m[1], strings.TrimSuffix(msg, m[0])
	}
	return code, msg
}

// Shares runs `potato shares -json`. An error may quote potato's own
// message, which can name files: show it in the window, not the log.
func (r *CLIProcessRunner) Shares(ctx context.Context) (lists.Shares, error) {
	out, err := r.capture(ctx, "list the saved shares", listTimeout, "shares", "-json")
	if err != nil {
		return lists.Shares{}, err
	}
	name := filepath.Base(r.Path)
	var l lists.Shares
	if err := json.Unmarshal(out, &l); err != nil {
		return lists.Shares{}, fmt.Errorf("couldn't read %s's share list (%d bytes)", name, len(out))
	}
	if l.Schema != lists.Schema {
		return lists.Shares{}, fmt.Errorf("%s lists shares in format %d, and this window reads %d: install both from the same release", name, l.Schema, lists.Schema)
	}
	return l, nil
}

// RemoveShare runs `potato share remove`, confirmed: the window asked for
// the share's name already.
func (r *CLIProcessRunner) RemoveShare(ctx context.Context, name string) error {
	_, err := r.capture(ctx, fmt.Sprintf("remove share %q", name), changeTimeout, "share", "remove", "-confirm", name, name)
	return err
}

// AdoptShare runs `potato share adopt`, and returns what its report says
// happened, which names no files: a cleared or undone earlier move, then
// the move. Its advice on what to type in a terminal is left out.
func (r *CLIProcessRunner) AdoptShare(ctx context.Context, name string) (string, error) {
	out, err := r.capture(ctx, fmt.Sprintf("move the default identity into share %q", name), changeTimeout, "share", "adopt", name)
	if err != nil {
		return "", err
	}
	return adoptReport(string(out)), nil
}

// adoptReport keeps the lines of `potato share adopt`'s report that say
// what it did; the first line if none does.
func adoptReport(out string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n")), "\n")
	var said []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		for _, p := range []string{"Cleared ", "Undid ", "Finished ", "Moved "} {
			if strings.HasPrefix(line, p) {
				said = append(said, line)
				break
			}
		}
	}
	if len(said) == 0 {
		return strings.TrimSpace(lines[0])
	}
	return strings.Join(said, " ")
}

// ShareRow is a saved share as the Host screen lists it. The default
// identity is always listed, as plain `potato host` would start it.
type ShareRow struct {
	// Name is the share's name; "" is the default identity.
	Name  string `json:"name"`
	Label string `json:"label"`
	// Service says what it shares, and TCP, UDP and Target the same in
	// parts ("" when unknown).
	Service string `json:"service"`
	TCP     string `json:"tcp"`
	UDP     string `json:"udp"`
	Target  string `json:"target"`
	Status  string `json:"status"`
	Friends string `json:"friends"`
	// Problem says why its record can't be read, naming the file.
	Problem string `json:"problem,omitempty"`
	// CanMove says `potato share adopt` would move this row, the default
	// identity, into a saved share: it has a readable record, and no
	// other move is unfinished.
	CanMove bool `json:"canMove,omitempty"`
}

// AppOption is a catalog app a new share can serve.
type AppOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Ports  string `json:"ports"`
	Status string `json:"status"`
}

// appOptions lists the catalog this window was built with: the CLI's is
// the same, or the window refuses to run it.
func appOptions() []AppOption {
	out := []AppOption{}
	for _, p := range apps.All() {
		var eps []stream.Endpoint
		for _, e := range p.Endpoints {
			eps = append(eps, stream.Endpoint{Proto: e.Proto, Port: e.Port})
		}
		out = append(out, AppOption{ID: p.ID, Name: p.Name, Ports: describePorts(eps), Status: p.Status})
	}
	return out
}

// shareNamePattern is the CLI's rule for share names, checked here too so
// a typo is caught before anything starts. The CLI checks again.
var shareNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// defaultService is what plain `potato host` shares for a default identity
// from before records existed: the ports it always shared then (the first
// test target's, SPT/Fika's) on this machine. A new identity shares
// nothing until told what.
var defaultService = stream.Service{App: apps.Custom, Target: "127.0.0.1", Ports: []stream.Endpoint{
	{Proto: "tcp", Port: mustPort(invite.DefaultTCP)}, {Proto: "udp", Port: mustPort(invite.DefaultUDP)},
}}

func mustPort(s string) uint16 {
	var p uint16
	if _, err := fmt.Sscan(s, &p); err != nil {
		panic(err)
	}
	return p
}

// shareRows turns the CLI's list into rows, the default identity first:
// plain `potato host` starts it, listed or not.
func shareRows(l lists.Shares) []ShareRow {
	rows := []ShareRow{}
	haveDefault := false
	for _, sh := range l.Shares {
		haveDefault = haveDefault || sh.Default
	}
	switch {
	case l.Adopted != nil:
		row := ShareRow{Label: "Default identity", Status: "moved", Service: fmt.Sprintf("moved to share %q", l.Adopted.Share)}
		if l.Adopted.Removed {
			row.Problem = "That share was removed, with its invite. Create a new share for a new invite."
		} else {
			row.Problem = fmt.Sprintf("Use share %q: it has this identity's invite and friends.", l.Adopted.Share)
		}
		rows = append(rows, row)
	case !haveDefault:
		// potato serves any app: a new identity shares nothing until told
		// what to share.
		rows = append(rows, ShareRow{Label: "Default identity", Status: "not created yet", Service: "nothing chosen yet", Friends: "no friends yet"})
	}
	for _, sh := range l.Shares {
		row := ShareRow{Name: sh.Name, Label: sh.Name, Status: sh.Status}
		if sh.Default {
			row.Name, row.Label = "", "Default identity"
		}
		switch {
		case sh.Friends == nil:
			row.Friends = "guest list unreadable"
		case *sh.Friends == 1:
			row.Friends = "1 approved friend"
		default:
			row.Friends = fmt.Sprintf("%d approved friends", *sh.Friends)
		}
		row.CanMove = sh.Default && sh.Record != nil && l.Adoption == nil
		switch {
		case sh.Record != nil:
			row = serviceRow(row, *sh.Record)
		case sh.RecordError != "":
			row.Service = "unknown: its record can't be read"
			row.Problem = recordProblem(sh.RecordError, sh.RecordFile)
		case sh.Default:
			row = serviceRow(row, defaultService)
		default:
			row.Service = "nothing recorded yet"
		}
		rows = append(rows, row)
	}
	return rows
}

func serviceRow(row ShareRow, s stream.Service) ShareRow {
	row.Service, row.Target = describeService(s), s.Target
	var tcp, udp []string
	for _, p := range s.Ports {
		switch p.Proto {
		case "tcp":
			tcp = append(tcp, fmt.Sprint(p.Port))
		case "udp":
			udp = append(udp, fmt.Sprint(p.Port))
		}
	}
	row.TCP, row.UDP = strings.Join(tcp, ", "), strings.Join(udp, ", ")
	return row
}

func recordProblem(code, file string) string {
	switch code {
	case "record-invalid":
		return "its record is damaged: " + file
	case "record-too-new":
		return "its record is from a newer potato: " + file
	}
	return "its record can't be read: " + file
}

// defaultUnset reports that the default identity has never been made, so
// plain `potato host` would ask what to share.
func defaultUnset(l lists.Shares) bool {
	if l.Adopted != nil {
		return false
	}
	for _, sh := range l.Shares {
		if sh.Default {
			return false
		}
	}
	return true
}

// sharesNote explains an unfinished adoption, which blocks starts.
func sharesNote(a *lists.Adoption) string {
	switch {
	case a == nil:
		return ""
	case a.Name == "":
		return "A move of the default identity into a saved share was interrupted, and its notes are damaged. Run `potato share adopt` in a terminal to sort it out."
	}
	return fmt.Sprintf("Moving the default identity into share %q is unfinished. Finish the move finishes it, or undoes it if it hadn't got far enough.", a.Name)
}

// RefreshShares reads the saved shares again. A failure is shown in the
// shares panel rather than returned: potato's message may name files,
// and returned errors go to the visible log. Until a listing succeeds
// there are no rows.
func (s *PotatoService) RefreshShares() error {
	if s.deps.Shares == nil {
		return nil
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	// A refresh asked for from now on needs another listing.
	s.refreshQueued.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*listTimeout)
	defer cancel()
	// A share a create run saved counts only if this listing started
	// after that run ended: one already under way may predate the share.
	s.mu.Lock()
	created := s.selectCreated
	s.mu.Unlock()
	l, err := s.deps.Shares.Shares(ctx)
	s.mu.Lock()
	forgot, selected := false, false
	if err != nil {
		s.state.SharesError = err.Error()
	} else {
		s.state.SharesError = ""
		s.state.Shares = shareRows(l)
		// A create run that ended early may have saved its share: once
		// it's listed, Start hosting starts it, not the one before.
		if name := s.selectCreated; name != "" && name == created && s.hostCancel == nil {
			s.selectCreated = ""
			if s.listedLocked(name) {
				s.state.HostShare, s.hostNew, selected = name, s.selectNew, true
			}
		}
		// Once potato has recorded a share this window created, its record
		// says what it serves: passing the service again would override
		// changes made since in a terminal (custom ports and target
		// replace the record's). Listed isn't enough: a share is listed
		// from its key before its record is written.
		if name := s.state.HostShare; name != "" && s.hostNew != (HostOptions{}) {
			for _, sh := range l.Shares {
				if sh.Name == name && sh.Record != nil {
					s.hostNew = HostOptions{}
				}
			}
		}
		s.state.SharesNote = sharesNote(l.Adoption)
		s.state.DefaultUnset = defaultUnset(l)
		s.pendingAdoption = ""
		if l.Adoption != nil {
			s.pendingAdoption = l.Adoption.Name
		}
		s.state.AdoptionPending = s.pendingAdoption != ""
		// A remembered share that is gone (removed in a terminal, say)
		// would be made again from scratch: start the default instead.
		// One this window just created isn't listed until it starts.
		if name := s.state.HostShare; name != "" && s.hostCancel == nil && s.hostNew == (HostOptions{}) && !s.listedLocked(name) {
			s.state.HostShare, forgot = "", true
			s.clearHostRefusalLocked()
			s.state.SharesMessage = fmt.Sprintf("Share %q is gone, so Start hosting no longer starts it.", name)
		}
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	if forgot || selected {
		s.saveSettings()
	}
	return nil
}

// refreshSharesLater refreshes the list in the background, after a host
// run's state changed: one refresh at most waits behind the running one,
// and none starts once the window is closing.
func (s *PotatoService) refreshSharesLater() {
	if s.deps.Shares == nil || s.closing.Load() || !s.refreshQueued.CompareAndSwap(false, true) {
		return
	}
	go s.RefreshShares()
}

// clearHostRefusalLocked drops any pending host refusal and audience-change
// confirmation state when the selected share changes, disappears, or moves.
func (s *PotatoService) clearHostRefusalLocked() {
	s.state.HostRefusal = nil
	s.keepDigest, s.keepShare, s.keepNew = "", "", HostOptions{}
	if s.state.Host.Phase == PhaseError {
		s.state.Host = TunnelState{Phase: PhaseIdle}
	}
}

// SelectShare picks the share Start hosting starts, now and next time the
// window opens: "" is the default identity.
func (s *PotatoService) SelectShare(name string) error {
	s.mu.Lock()
	if s.hostCancel != nil {
		s.mu.Unlock()
		return errors.New("stop hosting before picking another share")
	}
	if name != "" && !s.listedLocked(name) {
		s.mu.Unlock()
		return fmt.Errorf("there's no saved share %q; refresh the list", name)
	}
	s.state.HostShare, s.hostNew = name, HostOptions{}
	s.selectCreated, s.selectNew = "", HostOptions{}
	s.clearHostRefusalLocked()
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	s.saveSettings()
	return nil
}

// beginShareChange marks a removal or move as running, unless one already
// is: Start hosting waits for it, so a share isn't started as it goes.
// check, run under s.mu first, refuses the change. The returned end
// clears the mark.
func (s *PotatoService) beginShareChange(check func() error) (end func(), err error) {
	s.mu.Lock()
	if s.state.SharesBusy {
		s.mu.Unlock()
		return nil, errors.New("another share change is still running")
	}
	if err := check(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.state.SharesBusy = true
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	return func() { s.update(func(state *UIState) { state.SharesBusy = false }) }, nil
}

// shareChangeFailed shows why a change failed in the shares panel, where
// potato's words may name files, and returns an error that doesn't.
func (s *PotatoService) shareChangeFailed(what string, err error) error {
	s.update(func(state *UIState) {
		state.SharesError, state.SharesMessage = err.Error(), ""
	})
	return fmt.Errorf("couldn't %s; the Shares panel says why", what)
}

// RemoveShare deletes a stopped saved share: its identity, so its invites
// stop working for good, and its guest list. confirm must repeat the name.
func (s *PotatoService) RemoveShare(name, confirm string) error {
	if s.deps.Shares == nil {
		return errors.New("potato isn't available to remove shares")
	}
	end, err := s.beginShareChange(func() error {
		switch {
		case name == "" || !s.listedLocked(name):
			return errors.New("pick a saved share in the list to remove")
		case confirm != name:
			return errors.New("type the share's name to confirm removing it")
		case s.hostCancel != nil && s.state.HostShare == name:
			return errors.New("stop hosting it before removing it")
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer end()
	ctx, cancel := context.WithTimeout(context.Background(), 2*changeTimeout)
	defer cancel()
	if err := s.deps.Shares.RemoveShare(ctx, name); err != nil {
		return s.shareChangeFailed(fmt.Sprintf("remove share %q", name), err)
	}
	forgot := false
	s.update(func(state *UIState) {
		state.SharesError = ""
		state.SharesMessage = fmt.Sprintf("Removed share %q: its invites no longer work.", name)
		// Nothing started meanwhile: starts wait for the change.
		if state.HostShare == name && s.hostCancel == nil {
			state.HostShare, s.hostNew, forgot = "", HostOptions{}, true
			s.clearHostRefusalLocked()
		} else if s.keepShare == name {
			s.clearHostRefusalLocked()
		}
	})
	if forgot {
		s.saveSettings()
	}
	return s.RefreshShares()
}

// AdoptShare moves the default identity into a new saved share, with its
// invite and friends, and hosts that share from then on. For an
// interrupted move into name, potato finishes or undoes it.
func (s *PotatoService) AdoptShare(name string) error {
	if s.deps.Shares == nil {
		return errors.New("potato isn't available to move the identity")
	}
	name = strings.TrimSpace(name)
	if !shareNamePattern.MatchString(name) {
		return errNameRule
	}
	end, err := s.beginShareChange(func() error {
		if s.hostCancel != nil && s.state.HostShare == "" {
			return errors.New("stop hosting the default identity before moving it")
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer end()
	ctx, cancel := context.WithTimeout(context.Background(), 2*changeTimeout)
	defer cancel()
	report, err := s.deps.Shares.AdoptShare(ctx, name)
	if err != nil {
		return s.shareChangeFailed(fmt.Sprintf("move the default identity into share %q", name), err)
	}
	s.update(func(state *UIState) {
		state.SharesError, state.SharesMessage = "", report
	})
	s.RefreshShares()
	// Host the share it moved to, unless the move was only undone.
	s.mu.Lock()
	moved := s.listedLocked(name) && s.hostCancel == nil
	if moved {
		s.state.HostShare, s.hostNew = name, HostOptions{}
	}
	if s.hostCancel == nil {
		s.clearHostRefusalLocked()
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	if moved {
		s.saveSettings()
	}
	return nil
}

// ResumeAdoption finishes or undoes the interrupted move the shares panel
// warns about.
func (s *PotatoService) ResumeAdoption() error {
	s.mu.Lock()
	name := s.pendingAdoption
	s.mu.Unlock()
	if name == "" {
		return errors.New("there's no interrupted move this window can finish: run `potato share adopt` in a terminal")
	}
	return s.AdoptShare(name)
}

func (s *PotatoService) listedLocked(name string) bool {
	for _, row := range s.state.Shares {
		if row.Name == name {
			return true
		}
	}
	return false
}

// CreateShare starts hosting appID as a new saved share: its own identity,
// invite and guest list, which Start hosting then starts.
//
// The selection changes once the share exists: when it goes online, or
// when a run that ended early is found to have saved it.
func (s *PotatoService) CreateShare(name, appID string) error {
	name = strings.TrimSpace(name)
	if !shareNamePattern.MatchString(name) {
		// Don't quote what was typed: errors reach the visible log.
		return errNameRule
	}
	if _, ok := apps.Lookup(appID); !ok {
		return fmt.Errorf("pick an app for share %q", name)
	}
	return s.createShare(HostOptions{Share: name, App: appID})
}

// CreateCustomShare starts hosting ports this window doesn't know as an
// app, as a new saved share: tcp and udp are comma-separated ports (one
// may be empty), and target the address the server listens on, "" for
// this PC. If the run ends before potato records the share, Start hosting
// passes them again.
func (s *PotatoService) CreateCustomShare(name, tcp, udp, target string) error {
	name = strings.TrimSpace(name)
	if !shareNamePattern.MatchString(name) {
		return errNameRule
	}
	opts := HostOptions{Share: name, App: apps.Custom}
	var err error
	if opts.TCP, err = portsField("TCP", tcp); err != nil {
		return err
	}
	if opts.UDP, err = portsField("UDP", udp); err != nil {
		return err
	}
	if opts.TCP == "" && opts.UDP == "" {
		return errors.New("give at least one TCP or UDP port to share")
	}
	if target = strings.TrimSpace(target); target != "" {
		// No zone: potato would record it, and dial an interface name
		// that may not exist. An IPv4 address written as IPv6 is
		// recorded as IPv4.
		a, err := netip.ParseAddr(target)
		if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return errors.New("the server address is an IP address, such as 127.0.0.1 for this PC or the server's LAN address")
		}
		opts.Target = a.Unmap().String()
	}
	return s.createShare(opts)
}

// errNameRule is the share-name rule, for a name that breaks it. It
// doesn't quote what was typed: errors reach the visible log.
var errNameRule = errors.New("a share name is 1-32 lowercase letters, digits, - or _, starting with a letter or digit")

// portsField checks a typed list of proto ports, and returns it as potato
// takes it: comma-separated, without spaces or repeats.
func portsField(proto, typed string) (string, error) {
	ports, err := invite.ParsePorts(typed)
	if err != nil {
		return "", fmt.Errorf("the %s ports are numbers from 1 to 65535, separated by commas", proto)
	}
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(int(p))
	}
	return strings.Join(parts, ","), nil
}

// createShare starts opts.Share, which must not exist yet, as a new saved
// share serving opts' service.
func (s *PotatoService) createShare(opts HostOptions) error {
	// One made in a terminal meanwhile is an existing share, perhaps of
	// another app: list the shares again before deciding.
	s.RefreshShares()
	s.mu.Lock()
	listed := s.listedLocked(opts.Share)
	listFailed := s.state.SharesError != ""
	s.mu.Unlock()
	if listFailed {
		return errors.New("couldn't check the share name; the Shares panel says why")
	}
	if listed {
		return fmt.Errorf("share %q already exists: pick it in the list, or choose another name", opts.Share)
	}
	opts.CreateOnly = true
	return s.startHost(opts, false)
}

// cappedBuffer keeps the first max bytes written to it (maxCapsOutput if
// max is 0).
type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	limit := b.max
	if limit == 0 {
		limit = maxCapsOutput
	}
	if room := limit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
