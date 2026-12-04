//go:build !windows

package main

import (
	"os/exec"
	"path/filepath"
	"syscall"
)

// startApp starts an application in its own process group, so Ctrl+C in
// potato's terminal doesn't reach it: stopping potato leaves it running.
func startApp(exe string, args []string) (*exec.Cmd, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
