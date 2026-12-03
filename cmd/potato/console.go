package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
)

const consoleHelp = `commands:
  list                  show friends: pending, allowed, blocked
  allow <id> [name]     let a friend in (and optionally name them)
  deny <id>             refuse a pending friend; they stay blocked
  kick <id>             disconnect a friend and block them
  help                  show this
IDs can be shortened to any unique prefix, or replaced by the friend's name.`

// disconnecter is the part of tailcat.Server the console needs.
type disconnecter interface {
	DisconnectClient(k key.NodePublic) bool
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

func handleCommand(line string, store *access.Store, srv disconnecter) string {
	f := strings.Fields(line)
	if len(f) == 0 {
		return ""
	}
	// rest is everything after the command, so names with spaces work.
	rest := strings.Join(f[1:], " ")
	switch strings.ToLower(f[0]) {
	case "help", "?":
		return consoleHelp
	case "list", "ls":
		return formatList(store.List())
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
			return "error: " + err.Error()
		}
		return "allowed " + e.Label() + "; they'll connect within a few seconds"
	case "deny", "block", "kick", "revoke":
		// Block before disconnecting: a disconnected client that is still
		// allowed would simply reconnect.
		e, err := store.Block(rest)
		var warn string
		if errors.Is(err, access.ErrNotSaved) {
			warn = "\nwarning: " + err.Error() + "; the block lasts until potato restarts"
		} else if err != nil {
			return "error: " + err.Error()
		}
		if srv.DisconnectClient(e.Key) {
			return "kicked and blocked " + e.Label() + " (`allow` them to undo)" + warn
		}
		return "blocked " + e.Label() + warn
	}
	return fmt.Sprintf("unknown command %q; type help", f[0])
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
