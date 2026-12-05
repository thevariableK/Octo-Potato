package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/tailscale/tailcat"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
)

// hostID is the short ID of the host's key in an invite; see
// joinplan.HostID.
func hostID(addr tailcat.Addr) string { return joinplan.HostID(addr) }

// staleInput is how soon after an error a line counts as typed before it.
const staleInput = 300 * time.Millisecond

// runLink handles a clicked potato:// link: the OS starts `potato link
// <uri>` in a new console window. It confirms before connecting, because a
// web page can trigger a link too, then joins with the invite's settings.
// The window closes when potato exits, so on failure it waits for Enter so
// the friend can read why.
func runLink(ctx context.Context, args []string, in io.Reader, out io.Writer) (err error) {
	var joined bool // whether we got as far as running join
	// Read the console in the background so Ctrl+C (which cancels ctx)
	// interrupts a prompt instead of racing it.
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	readLine := func() (string, bool) {
		select {
		case l, ok := <-lines:
			return l, ok
		case <-ctx.Done():
			return "", false
		}
	}
	defer func() {
		if ctx.Err() != nil {
			return // the user closed it on purpose
		}
		if err == nil && joined {
			// join only returns cleanly on Ctrl+C; anything else is a
			// failure the friend should get to read.
			err = errors.New("potato stopped unexpectedly")
		}
		if err != nil {
			fmt.Fprintf(out, "\nerror: %v\n\nPress Enter to close.", err)
			// Lines typed before the error (an extra Enter at the prompt)
			// arrive at once: only a later Enter closes the window.
			shown := time.Now()
			for {
				if _, ok := readLine(); !ok || time.Since(shown) > staleInput {
					break
				}
			}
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
	// Show exactly what join will do, from the same plan join follows.
	plan, err := joinplan.Resolve(inv, defaultTCP, defaultUDP, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Join a game server through potato?\n\n")
	plan.Preview(out, netip.MustParseAddr("127.0.0.1"))
	// Default no: the OS can start this from a web page, not only from a
	// link the friend chose to click.
	fmt.Fprintf(out, "\nOnly continue if a friend sent you this link. The host's window shows the same host ID.\nJoin? [y/N] ")
	answer, ok := readLine()
	if !ok {
		if ctx.Err() != nil {
			return nil
		}
		return errors.New("no answer (console closed)")
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
	default:
		fmt.Fprintln(out, "Not joining.")
		return nil
	}
	fmt.Fprintln(out)
	joined = true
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
