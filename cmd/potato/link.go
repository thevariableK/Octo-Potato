package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tailscale/tailcat"

	"github.com/thevariableK/literate-octo-potato/internal/access"
	"github.com/thevariableK/literate-octo-potato/internal/invite"
)

// hostID is the short ID of the host's key in an invite. The host's banner
// prints the same ID, so a friend can check a clicked link is really from
// the host they expect.
func hostID(addr tailcat.Addr) string {
	ci, err := tailcat.ParseAddr(addr)
	if err != nil {
		return "?"
	}
	return access.ID(ci.ServerPublic.NodePublic)
}

// runLink handles a clicked potato:// link: the OS starts `potato link
// <uri>` in a new console window. It confirms before connecting, because a
// web page can trigger a link too, then joins with the invite's settings.
// The window closes when potato exits, so on failure it waits for Enter so
// the friend can read why.
func runLink(ctx context.Context, args []string, in io.Reader, out io.Writer) (err error) {
	stdin := bufio.NewReader(in)
	defer func() {
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(out, "\nerror: %v\n\nPress Enter to close.", err)
			stdin.ReadString('\n')
			err = errShown
		}
	}()
	// Exactly one argument, and it must be a potato link: the OS passes
	// the URL as-is, and nothing in it may be taken as a flag.
	if len(args) != 1 || !strings.HasPrefix(strings.ToLower(args[0]), invite.Scheme+":") {
		return fmt.Errorf("link: expected a single %s:// link, got %q", invite.Scheme, strings.Join(args, " "))
	}
	inv, err := invite.Parse(args[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Join a game server through potato?\n\n  host ID: %s\n", hostID(inv.Addr))
	if inv.HasPorts {
		fmt.Fprintf(out, "  ports:   TCP %s, UDP %s\n", joinPorts(inv.TCP), joinPorts(inv.UDP))
	}
	fmt.Fprintf(out, "\nOnly continue if a friend sent you this link. The host's window shows the same host ID.\nJoin? [Y/n] ")
	answer, rerr := stdin.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes":
		if rerr != nil && answer == "" {
			return errors.New("no answer (console closed)")
		}
	default:
		fmt.Fprintln(out, "Not joining.")
		return nil
	}
	fmt.Fprintln(out)
	// "--" ends flag parsing, so the link can never be read as a flag.
	return joinFunc(ctx, []string{"--", args[0]})
}

// errShown is an error that has already been reported to the user.
var errShown = errors.New("shown")

// runInstall registers potato as the handler for potato:// links.
func runInstall(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("install: unexpected argument %q", args[0])
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := installLinkHandler(exe); err != nil {
		return err
	}
	fmt.Printf("potato:// links now open %s\n", exe)
	fmt.Printf("If you move potato.exe, run `potato install` again. `potato uninstall` removes the link handler.\n")
	return nil
}

func runUninstall(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("uninstall: unexpected argument %q", args[0])
	}
	if err := uninstallLinkHandler(); err != nil {
		return err
	}
	fmt.Println("potato:// links are no longer handled by potato.")
	return nil
}

// joinFunc is runJoin, replaceable in tests.
var joinFunc = runJoin
