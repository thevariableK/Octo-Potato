package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/launcher"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// sptCandidates are the folders searched for the SPT launcher's settings
// when -spt is "auto": wherever potato.exe lives (put it in the SPT
// folder), and the current directory.
func sptCandidates() []string {
	var c []string
	if exe, err := os.Executable(); err == nil {
		c = append(c, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		c = append(c, wd)
	}
	return c
}

// findLauncher resolves the -spt flag to a settings file. "off" disables
// launcher setup; "" means not found.
func findLauncher(spec string) (string, error) {
	switch spec {
	case "off":
		return "", nil
	case "auto", "":
		p, err := launcher.Find(sptCandidates()...)
		if errors.Is(err, launcher.ErrNotFound) {
			return "", nil
		}
		return p, err
	}
	p, err := launcher.Find(spec)
	if errors.Is(err, launcher.ErrNotFound) {
		return "", fmt.Errorf("-spt %s: no SPT_Runtime\\user\\Launcher\\LauncherSettings.json there", spec)
	}
	return p, err
}

// launcherEntry is the server entry join adds for a host.
func launcherEntry(hostID string, backend netip.AddrPort) launcher.Server {
	return launcher.Server{
		Name:      "potato: friend " + hostID,
		IpAddress: backend.String(),
		ServerId:  launcher.IDPrefix + hostID,
	}
}

// launcherPoll is how often a join waiting for the launcher to close
// checks again.
var launcherPoll = 2 * time.Second

// setupLauncher adds the host to the SPT launcher's server list. It never
// fails the join: on any problem it says how to add the server by hand. If
// the launcher is open, it waits in the background (until ctx ends) for it
// to close and then adds the server, so the friend doesn't have to restart
// anything. It reports whether the entry was added now; wait, if non-nil,
// is closed when a background wait finishes. What the friend should do is
// written to out, and each outcome is sent to ev as a launcher event.
func setupLauncher(ctx context.Context, out io.Writer, ev *events, spec, hostID string, backend netip.AddrPort) (added bool, wait <-chan struct{}) {
	manual := fmt.Sprintf("add a server at %s in the launcher and play.", backend)
	entry := launcherEntry(hostID, backend)
	report := func(state, reason string) {
		ev.emit(stream.Launcher{Type: stream.TypeLauncher, State: state, Reason: reason, Name: entry.Name, Address: entry.IpAddress})
	}
	path, err := findLauncher(spec)
	if err != nil {
		log.Printf("launcher setup skipped: %v", err)
		fmt.Fprintln(out, "To play, "+manual)
		report(stream.LauncherManual, stream.LauncherError)
		return false, nil
	}
	if path == "" {
		if spec != "off" {
			fmt.Fprintln(out, "To play, "+manual+" (Put potato.exe in your SPT folder, or pass -spt <folder>, and potato adds it for you.)")
			report(stream.LauncherManual, stream.LauncherNotFound)
		} else {
			fmt.Fprintln(out, "To play, "+manual)
			report(stream.LauncherManual, stream.LauncherOff)
		}
		return false, nil
	}
	if !launcher.CanDetectRunning {
		// Off Windows the launcher runs under Proton/Wine and can't be seen.
		// Only edit when explicitly asked, and say what's at stake.
		if spec == "auto" || spec == "" {
			fmt.Fprintln(out, "To play, "+manual+" (Pass -spt <folder> to let potato add it; close the launcher first.)")
			report(stream.LauncherManual, stream.LauncherUndetectable)
			return false, nil
		}
		fmt.Fprintln(out, "potato can't tell whether the SPT launcher is open on this system; it must be closed, or it will undo this change.")
		return applyLauncher(out, ev, path, entry, manual), nil
	}
	running, err := launcherRunning()
	if err != nil {
		log.Printf("couldn't check whether the SPT launcher is running (%v); not touching its settings", err)
		fmt.Fprintln(out, "To play, "+manual)
		report(stream.LauncherManual, stream.LauncherError)
		return false, nil
	}
	if !running {
		return applyLauncher(out, ev, path, entry, manual), nil
	}
	fmt.Fprintf(out, "The SPT launcher is open, so potato can't add the server yet (the launcher would overwrite the change).\n"+
		"Close the launcher and potato adds it automatically, then open the launcher again. Or %s\n", manual)
	report(stream.LauncherWaiting, "")
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(launcherPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if running, err := launcherRunning(); err != nil || running {
				continue
			}
			// The ticker and the end of the join can be due together:
			// a join that is ending leaves the settings alone.
			if ctx.Err() != nil {
				return
			}
			applyLauncher(out, ev, path, entry, manual)
			return
		}
	}()
	return false, done
}

// applyLauncher writes entry and reports the result, to out and as a
// launcher event.
func applyLauncher(out io.Writer, ev *events, path string, entry launcher.Server, manual string) bool {
	report := func(state, reason, name string) {
		ev.emit(stream.Launcher{Type: stream.TypeLauncher, State: state, Reason: reason, Name: name, Address: entry.IpAddress})
	}
	ch, err := launcher.Add(path, entry, false)
	if err != nil {
		log.Printf("launcher setup failed: %v", err)
		fmt.Fprintln(out, "To play, "+manual)
		report(stream.LauncherManual, stream.LauncherError, entry.Name)
		return false
	}
	// The entry may have been renamed in the launcher: name it as it is.
	name := cmp.Or(ch.Entry.Name, entry.Name)
	if ch.Backup != "" {
		log.Printf("saved your original launcher settings to %s", ch.Backup)
	}
	if len(ch.Removed) > 0 {
		log.Printf("removed %d older potato server(s) that pointed at the same address", len(ch.Removed))
	}
	switch {
	case len(ch.Added) > 0:
		fmt.Fprintf(out, "Added %q (%s) to the SPT launcher. Open the launcher, pick it, and play.\n", entry.Name, entry.IpAddress)
		report(stream.LauncherAdded, "", name)
	case len(ch.Updated) > 0:
		fmt.Fprintf(out, "Updated %q in the SPT launcher to %s. Open the launcher, pick it, and play.\n", name, entry.IpAddress)
		report(stream.LauncherUpdated, "", name)
	default:
		fmt.Fprintf(out, "This host is already in the SPT launcher as %q (%s). Open the launcher, pick it, and play.\n", name, entry.IpAddress)
		report(stream.LauncherPresent, "", name)
	}
	return true
}

// codeLauncherOpen refuses to edit the SPT launcher's settings while it
// runs: it would write its own over the change.
const codeLauncherOpen = "launcher-open"

// runLauncherCmd implements `potato launcher remove`: take potato's
// entries back out of the SPT launcher. With -json it prints what it found
// as a lists.LauncherCleanup, which names no files, and settings that
// -spt auto (or off) doesn't find are a result, not an error; a folder
// named with -spt that holds none still is one. Warnings go to stderr.
func runLauncherCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("launcher", flag.ExitOnError)
	spec := fs.String("spt", "auto", "SPT folder (or SPT_Runtime, or LauncherSettings.json); auto looks next to potato.exe")
	dry := fs.Bool("dry-run", false, "show what would change without writing")
	asJSON := fs.Bool("json", false, "print the result as JSON, without paths")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: potato launcher remove [-spt folder] [-dry-run] [-json]")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	// Accept flags after the subcommand too (`launcher remove -dry-run`).
	if fs.NArg() > 0 && fs.Arg(0) == "remove" {
		fs.Parse(fs.Args()[1:])
		if fs.NArg() != 0 {
			fs.Usage()
			return fmt.Errorf("launcher remove: unexpected argument %q", fs.Arg(0))
		}
	} else {
		fs.Usage()
		return errors.New("launcher: expected `remove`")
	}
	result := lists.LauncherCleanup{Schema: lists.Schema, DryRun: *dry}
	printJSON := func() error {
		b, err := json.Marshal(result)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n", b)
		return err
	}
	path, err := findLauncher(*spec)
	if err != nil {
		return err
	}
	if path == "" {
		if *asJSON {
			return printJSON()
		}
		return errors.New("SPT launcher settings not found; pass -spt <your SPT folder>")
	}
	result.Found = true
	if !*dry {
		if !launcher.CanDetectRunning {
			warn := out
			if *asJSON {
				warn = os.Stderr
			}
			fmt.Fprintln(warn, "potato can't tell whether the SPT launcher is open on this system; make sure it's closed.")
		} else if running, err := launcherRunning(); err != nil {
			return fmt.Errorf("couldn't check whether the SPT launcher is running (%v); close it and try again", err)
		} else if running {
			return &codedError{Code: codeLauncherOpen, Msg: "close the SPT launcher first; it would overwrite the change"}
		}
	}
	ch, err := launcher.Remove(path, *dry)
	if err != nil {
		return err
	}
	result.Servers = len(ch.Removed)
	if *asJSON {
		return printJSON()
	}
	if !ch.Changed() {
		fmt.Fprintf(out, "No potato servers in %s.\n", path)
		return nil
	}
	verb := "Removed"
	if *dry {
		verb = "Would remove"
	}
	fmt.Fprintf(out, "%s %d potato server(s) from %s.\n", verb, len(ch.Removed), path)
	if _, err := os.Stat(launcher.BackupPath(path)); err == nil {
		fmt.Fprintf(out, "Your settings from before potato's first change are in %s.\n", launcher.BackupPath(path))
	}
	return nil
}

// launcherRunning is launcher.Running, replaceable in tests.
var launcherRunning = launcher.Running
