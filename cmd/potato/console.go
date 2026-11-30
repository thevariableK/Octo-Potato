package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"tailscale.com/types/key"

	"github.com/thevariableK/literate-octo-potato/internal/access"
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

// runConsole reads host commands from r until EOF.
func runConsole(r io.Reader, w io.Writer, store *access.Store, srv disconnecter) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if out := handleCommand(sc.Text(), store, srv); out != "" {
			fmt.Fprintln(w, out)
		}
	}
}

func handleCommand(line string, store *access.Store, srv disconnecter) string {
	f := strings.Fields(line)
	if len(f) == 0 {
		return ""
	}
	arg := func(i int) string {
		if i < len(f) {
			return f[i]
		}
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
		e, err := store.Approve(arg(1), strings.Join(f[min(2, len(f)):], " "))
		if err != nil {
			return "error: " + err.Error()
		}
		return "allowed " + e.Label() + "; they'll connect within a few seconds"
	case "deny", "block":
		e, err := store.Block(rest)
		if err != nil {
			return "error: " + err.Error()
		}
		srv.DisconnectClient(e.Key)
		return "blocked " + e.Label()
	case "kick", "revoke":
		// Block before disconnecting: a disconnected client that is still
		// allowed would simply reconnect.
		e, err := store.Block(rest)
		if err != nil {
			return "error: " + err.Error()
		}
		if srv.DisconnectClient(e.Key) {
			return "kicked and blocked " + e.Label() + " (`allow` them to undo)"
		}
		return "blocked " + e.Label() + " (they weren't connected)"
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
		fmt.Fprintf(&b, "  %-8s %s", e.Status, e.Label())
	}
	return b.String()
}
