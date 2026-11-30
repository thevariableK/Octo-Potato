package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/thevariableK/literate-octo-potato/internal/launcher"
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

// setupLauncher adds the host to the SPT launcher's server list. It never
// fails the join: on any problem it says how to add the server by hand.
// It reports whether the entry is in place.
func setupLauncher(spec, hostID string, backend netip.AddrPort) bool {
	manual := fmt.Sprintf("In the launcher, add a server at %s and play.", backend)
	path, err := findLauncher(spec)
	if err != nil {
		log.Printf("launcher setup skipped: %v", err)
		fmt.Println(manual)
		return false
	}
	if path == "" {
		if spec != "off" {
			fmt.Println(manual + " (Put potato.exe in your SPT folder, or pass -spt <folder>, and potato adds it for you.)")
		} else {
			fmt.Println(manual)
		}
		return false
	}
	running, err := launcher.Running()
	if err != nil {
		log.Printf("couldn't check whether the SPT launcher is running: %v", err)
	}
	if running {
		fmt.Printf("The SPT launcher is open, so potato can't add the server (it would overwrite the change).\n"+
			"Close the launcher and run this link again, or %s\n", lowerFirst(manual))
		return false
	}
	entry := launcherEntry(hostID, backend)
	ch, err := launcher.Add(path, entry, false)
	if err != nil {
		log.Printf("launcher setup failed: %v", err)
		fmt.Println(manual)
		return false
	}
	if ch.Backup != "" {
		log.Printf("saved your original launcher settings to %s", ch.Backup)
	}
	switch {
	case len(ch.Added) > 0:
		fmt.Printf("Added %q (%s) to the SPT launcher. Open the launcher, pick it, and play.\n", entry.Name, entry.IpAddress)
	case len(ch.Updated) > 0:
		fmt.Printf("Updated %q in the SPT launcher to %s. Open the launcher, pick it, and play.\n", entry.Name, entry.IpAddress)
	default:
		fmt.Printf("%q is already in the SPT launcher. Open the launcher, pick it, and play.\n", entry.Name)
	}
	return true
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]|0x20) + s[1:]
}

// runLauncherCmd implements `potato launcher remove`: take potato's
// entries back out of the SPT launcher.
func runLauncherCmd(args []string) error {
	fs := flag.NewFlagSet("launcher", flag.ExitOnError)
	spec := fs.String("spt", "auto", "SPT folder (or SPT_Runtime, or LauncherSettings.json); auto looks next to potato.exe")
	dry := fs.Bool("dry-run", false, "show what would change without writing")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: potato launcher [-spt folder] [-dry-run] remove")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 || fs.Arg(0) != "remove" {
		fs.Usage()
		return errors.New("launcher: expected `remove`")
	}
	path, err := findLauncher(*spec)
	if err != nil {
		return err
	}
	if path == "" {
		return errors.New("SPT launcher settings not found; pass -spt <your SPT folder>")
	}
	if running, _ := launcher.Running(); running && !*dry {
		return errors.New("close the SPT launcher first; it would overwrite the change")
	}
	ch, err := launcher.Remove(path, *dry)
	if err != nil {
		return err
	}
	verb := "Removed"
	if *dry {
		verb = "Would remove"
	}
	if !ch.Changed() {
		fmt.Printf("No potato servers in %s.\n", path)
		return nil
	}
	fmt.Printf("%s %d potato server(s) from %s.\n", verb, len(ch.Removed), path)
	if _, err := os.Stat(launcher.BackupPath(path)); err == nil {
		fmt.Printf("Your settings from before potato's first change are in %s.\n", launcher.BackupPath(path))
	}
	return nil
}
