package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// Lister reads the CLI's saved shares. The list holds paths into the
// user's home folder, so it is captured, never copied to the visible log.
type Lister interface {
	Shares(ctx context.Context) (lists.Shares, error)
}

// listTimeout bounds `potato shares -json`; maxListOutput bounds what is
// read of it.
const (
	listTimeout   = 10 * time.Second
	maxListOutput = 1 << 20
)

// Shares runs `potato shares -json`. An error may quote potato's own
// message, which can name files: show it in the window, not the log.
func (r *CLIProcessRunner) Shares(ctx context.Context) (lists.Shares, error) {
	if err := r.compat.ensure(ctx, r.Path, r.prefix); err != nil {
		return lists.Shares{}, err
	}
	qctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	cmd := exec.CommandContext(qctx, r.Path, append(append([]string(nil), r.prefix...), "shares", "-json")...)
	hideConsole(cmd)
	out, errOut := &cappedBuffer{max: maxListOutput}, &cappedBuffer{}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	name := filepath.Base(r.Path)
	switch {
	case ctx.Err() != nil:
		return lists.Shares{}, ctx.Err()
	case qctx.Err() != nil:
		return lists.Shares{}, fmt.Errorf("couldn't list the saved shares: %s didn't answer within %v", name, listTimeout)
	case runErr != nil:
		if msg := firstLine(errOut.Bytes()); msg != "" {
			return lists.Shares{}, fmt.Errorf("couldn't list the saved shares: %s", msg)
		}
		return lists.Shares{}, fmt.Errorf("couldn't list the saved shares: %s failed (%v)", name, runErr)
	}
	var l lists.Shares
	if err := json.Unmarshal(out.Bytes(), &l); err != nil {
		return lists.Shares{}, fmt.Errorf("couldn't read %s's share list (%d bytes)", name, out.Len())
	}
	if l.Schema != lists.Schema {
		return lists.Shares{}, fmt.Errorf("%s lists shares in format %d, and this window reads %d: install both from the same release", name, l.Schema, lists.Schema)
	}
	return l, nil
}

func firstLine(b []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(line)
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

// defaultService is what plain `potato host` shares with nothing
// recorded: SPT/Fika's ports on this machine.
var defaultService = stream.Service{App: "fika", Target: "127.0.0.1", Ports: []stream.Endpoint{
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
			row.Problem = "That share was removed, with its invite. Run `potato host -new` in a terminal for a new one."
		} else {
			row.Problem = fmt.Sprintf("Use share %q: it has this identity's invite and friends.", l.Adopted.Share)
		}
		rows = append(rows, row)
	case !haveDefault:
		rows = append(rows, serviceRow(ShareRow{Label: "Default identity", Status: "not created yet", Friends: "no friends yet"}, defaultService))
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

// sharesNote explains an unfinished adoption, which blocks starts.
func sharesNote(a *lists.Adoption) string {
	switch {
	case a == nil:
		return ""
	case a.Name == "":
		return "A move of the default identity into a saved share was interrupted, and its notes are damaged. Run `potato share adopt` in a terminal to sort it out."
	}
	return fmt.Sprintf("Moving the default identity into share %q is unfinished. Run `potato share adopt %s` in a terminal to finish or undo it.", a.Name, a.Name)
}

// RefreshShares reads the saved shares again. A failure is shown in the
// shares panel rather than returned: potato's message may name files,
// and returned errors go to the visible log. Until a listing succeeds
// there are no rows.
func (s *PotatoService) RefreshShares() error {
	if s.deps.Lister == nil {
		return nil
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	// A refresh asked for from now on needs another listing.
	s.refreshQueued.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*listTimeout)
	defer cancel()
	l, err := s.deps.Lister.Shares(ctx)
	s.mu.Lock()
	if err != nil {
		s.state.SharesError = err.Error()
	} else {
		s.state.SharesError = ""
		s.state.Shares = shareRows(l)
		s.state.SharesNote = sharesNote(l.Adoption)
	}
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	return nil
}

// refreshSharesLater refreshes the list in the background, after a host
// run's state changed: one refresh at most waits behind the running one,
// and none starts once the window is closing.
func (s *PotatoService) refreshSharesLater() {
	if s.deps.Lister == nil || s.closing.Load() || !s.refreshQueued.CompareAndSwap(false, true) {
		return
	}
	go s.RefreshShares()
}

// SelectShare picks the share Start hosting starts: "" is the default
// identity.
func (s *PotatoService) SelectShare(name string) error {
	s.mu.Lock()
	defer func() {
		state := s.snapshotLocked()
		s.mu.Unlock()
		s.emit(state)
	}()
	if s.hostCancel != nil {
		return errors.New("stop hosting before picking another share")
	}
	if name != "" && !s.listedLocked(name) {
		return fmt.Errorf("there's no saved share %q; refresh the list", name)
	}
	s.state.HostShare, s.hostApp = name, ""
	s.state.HostRefusal = nil
	s.keepDigest, s.keepShare = "", ""
	if s.state.Host.Phase == PhaseError {
		s.state.Host = TunnelState{Phase: PhaseIdle}
	}
	return nil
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
// Until potato records the share, which it does once the start gets far
// enough, Start hosting passes the app again: otherwise a share whose
// first start was refused would start as plain potato's Fika ports.
func (s *PotatoService) CreateShare(name, appID string) error {
	name = strings.TrimSpace(name)
	if !shareNamePattern.MatchString(name) {
		// Don't quote what was typed: errors reach the visible log.
		return errors.New("a share name is 1-32 lowercase letters, digits, - or _, starting with a letter or digit")
	}
	if _, ok := apps.Lookup(appID); !ok {
		return fmt.Errorf("pick an app for share %q", name)
	}
	// One made in a terminal meanwhile is an existing share, perhaps of
	// another app: list the shares again before deciding.
	s.RefreshShares()
	s.mu.Lock()
	listed := s.listedLocked(name)
	s.mu.Unlock()
	if listed {
		return fmt.Errorf("share %q already exists: pick it in the list, or choose another name", name)
	}
	return s.startHost(HostOptions{Share: name, App: appID})
}

// cappedBuffer keeps the first max bytes written to it (maxCapsOutput if
// max is 0).
type cappedBuffer struct {
	bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	limit := b.max
	if limit == 0 {
		limit = maxCapsOutput
	}
	if room := limit - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
