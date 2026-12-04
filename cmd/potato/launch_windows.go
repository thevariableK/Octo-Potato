//go:build windows

package main

import (
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Process creation flags.
const (
	detachedProcess        = 0x00000008
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
)

// startApp starts an application on its own, so that stopping potato
// leaves it running: without potato's console (closing that would close
// a console program), in its own process group (Ctrl+C in potato's
// terminal doesn't reach it), and out of potato's job object if that
// allows it (the companion's job ends everything in it when the window
// closes).
func startApp(exe string, args []string) (*exec.Cmd, error) {
	cmd := appCommand(exe, args, detachedProcess|createNewProcessGroup|createBreakawayFromJob)
	err := cmd.Start()
	if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		// A job that doesn't allow breakaway: start the app inside it.
		cmd = appCommand(exe, args, detachedProcess|createNewProcessGroup)
		if err = cmd.Start(); err == nil {
			log.Printf("note: the app runs in the same job as potato, so whatever ends that job (the program that started potato, say) ends the app too")
		}
	}
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

func appCommand(exe string, args []string, flags uint32) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	return cmd
}
