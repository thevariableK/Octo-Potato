package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

const consoleHelp = `commands:
  list                  show friends: pending, allowed, blocked
  allow <id> [name]     let a friend in (and optionally name them)
  deny <id>             refuse a pending friend; they stay blocked
  kick <id>             disconnect a friend and block them
  name <id> <name>      rename an allowed friend (by ID only)
  help                  show this
IDs can be shortened to any unique prefix, or replaced by the friend's name,
except to let someone new or blocked in: allow them by their whole ID (or a
blocked friend by name).`

// disconnecter is the part of tailcat.Server the console needs.
type disconnecter interface {
	DisconnectClient(k key.NodePublic) bool
}

// kicker disconnects a client from the tunnel and closes the connections
// and flows it has open to the game server, which would otherwise carry
// on (see forward.HostTarget.ClosePeer).
type kicker struct {
	srv  disconnecter
	host interface{ ClosePeer(key.NodePublic) bool }
}

func (k kicker) DisconnectClient(c key.NodePublic) bool {
	// Connections first, while the tunnel can still carry their close to
	// the friend's side.
	closed := k.host.ClosePeer(c)
	cut := k.srv.DisconnectClient(c)
	return cut || closed
}

// runConsole reads host commands from r until EOF, then says so: without a
// console nobody can approve new friends. after, if set, runs after each
// command.
func runConsole(r io.Reader, w io.Writer, store *access.Store, srv disconnecter, open bool, after func()) {
	why := readConsole(r, w, store, srv, after)
	if open {
		fmt.Fprintf(w, "console stopped (%s); friends with the invite can still join, but you can't kick anyone.\n", why)
		return
	}
	fmt.Fprintf(w, "console stopped (%s); new friends can't be approved. Run potato in a terminal, or use -open.\n", why)
}

// readConsole runs host commands from r, answering on w, until EOF. It
// returns why it stopped. after, if set, runs after each command.
func readConsole(r io.Reader, w io.Writer, store *access.Store, srv disconnecter, after func()) string {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		out := handleCommand(sc.Text(), store, srv)
		if out == "" {
			continue // a blank line
		}
		fmt.Fprintln(w, out)
		if after != nil {
			after()
		}
	}
	if err := sc.Err(); err != nil {
		return err.Error()
	}
	return "input closed"
}

// answer is what one console command did.
type answer struct {
	// text is the reply for people when the command worked; "" for a
	// blank line.
	text string
	// friend is the full ID of the friend the command acted on, if any.
	friend string
	// warning qualifies a command that worked, e.g. a block that wasn't
	// saved.
	warning string
	// err says why the command didn't do what it says, and code is its
	// stable code, if it has one.
	err  error
	code string
}

// Command error codes, in acknowledgements.
const (
	codeUnknownCommand = "unknown-command"
	// codeStopping: potato was stopping, so the command didn't run.
	codeStopping = "stopping"
)

// String is the answer as the console prints it.
func (a answer) String() string {
	switch {
	case a.code == codeUnknownCommand:
		return a.err.Error()
	case a.err != nil:
		return "error: " + a.err.Error()
	case a.warning != "":
		return a.text + "\nwarning: " + a.warning
	}
	return a.text
}

func handleCommand(line string, store *access.Store, srv disconnecter) string {
	return runCommand(line, store, srv).String()
}

func runCommand(line string, store *access.Store, srv disconnecter) answer {
	f := strings.Fields(line)
	if len(f) == 0 {
		return answer{}
	}
	// rest is everything after the command, so names with spaces work.
	rest := strings.Join(f[1:], " ")
	switch strings.ToLower(f[0]) {
	case "help", "?":
		return answer{text: consoleHelp}
	case "list", "ls":
		return answer{text: formatList(store.List())}
	case "allow", "approve":
		var e access.Entry
		var err error
		if _, lerr := store.Lookup(rest); lerr == nil || len(f) < 3 {
			// The whole line names a friend (e.g. `allow Alice Smith` to
			// undo a kick), or there is no new name to give.
			e, err = store.Approve(rest, "")
		} else {
			e, err = store.Approve(f[1], strings.Join(f[2:], " "))
		}
		if err != nil {
			return answer{err: err}
		}
		return answer{text: "allowed " + e.Label() + "; they'll connect within a few seconds", friend: access.ID(e.Key)}
	case "name", "rename":
		if len(f) < 3 {
			return answer{err: errors.New("usage: name <id> <new name>")}
		}
		e, err := store.Rename(f[1], strings.Join(f[2:], " "))
		if err != nil {
			return answer{err: err}
		}
		return answer{text: "renamed " + e.Label(), friend: access.ID(e.Key)}
	case "deny", "block", "kick", "revoke":
		// Block before disconnecting: a disconnected client that is still
		// allowed would simply reconnect.
		e, err := store.Block(rest)
		a := answer{friend: access.ID(e.Key)}
		if errors.Is(err, access.ErrNotSaved) {
			a.warning = err.Error() + "; the block lasts until potato restarts"
		} else if err != nil {
			return answer{err: err}
		}
		a.text = "blocked " + e.Label()
		if srv.DisconnectClient(e.Key) {
			a.text = "kicked and blocked " + e.Label() + " (`allow` them to undo)"
		}
		return a
	}
	return answer{err: fmt.Errorf("unknown command %q; type help", f[0]), code: codeUnknownCommand}
}

// parseCommand reads one stdin line in events mode: a stream.Command, or a
// line as typed (no ID). ok is false for a JSON line that isn't a command.
func parseCommand(line string) (cmd stream.Command, ok bool) {
	if !strings.HasPrefix(strings.TrimSpace(line), "{") {
		return stream.Command{Line: line}, true
	}
	if err := json.Unmarshal([]byte(line), &cmd); err != nil || cmd.ID == "" {
		return stream.Command{}, false
	}
	return cmd, true
}

// runEventsCommand runs one stdin line in events mode. A command with an
// ID is answered by an ack event, after the guests snapshot it caused;
// one without is answered on w, as in a terminal.
func runEventsCommand(line string, store *access.Store, srv disconnecter, ev *events, w io.Writer, guests func()) {
	cmd, ok := parseCommand(line)
	if !ok {
		log.Printf("ignored a JSON line on stdin that isn't a command with an ID")
		return
	}
	a := runCommand(cmd.Line, store, srv)
	if cmd.ID == "" {
		if out := a.String(); out != "" {
			fmt.Fprintln(w, out)
			guests()
		}
		return
	}
	guests()
	ev.emit(newAck(cmd.ID, a))
}

func formatList(es []access.Entry) string {
	if len(es) == 0 {
		return "no friends yet; share the invite"
	}
	var b strings.Builder
	for i, e := range es {
		if i > 0 {
			b.WriteByte('\n')
		}
		st := e.Status.String()
		if e.Transient {
			st = "open" // let in by -open, for this session only
		}
		fmt.Fprintf(&b, "  %-8s %s", st, e.Label())
	}
	return b.String()
}
