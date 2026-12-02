package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/protocol"
)

// linkKeyPath is where the per-user potato:// handler lives.
var linkKeyPath = protocol.ClassesPath(invite.Scheme)

func installLinkHandler(exe string) error {
	return registerScheme(linkKeyPath, exe)
}

func uninstallLinkHandler() error {
	return unregisterScheme(linkKeyPath)
}

func registerScheme(path, exe string) error {
	return protocol.RegisterAt(path, protocol.Handler{Exe: exe, Verb: "link"})
}

// unregisterScheme removes potato's handler at path (registered from any
// potato.exe path, so it works after the exe has moved). It refuses if the
// handler belongs to another program, and a missing handler is fine.
func unregisterScheme(path string) error {
	err := protocol.UnregisterAt(path, protocol.IsCLICommand)
	if !errors.Is(err, protocol.ErrNotOwner) {
		return err
	}
	if cmd, _, _ := protocol.CommandAt(path); protocol.IsCompanionCommand(cmd) {
		return fmt.Errorf("potato:// links open the potato-ui window (%q); not removing it. Use Disable in that window", cmd)
	}
	return fmt.Errorf("potato:// %w", err)
}

// copyToClipboard uses clip.exe, which ships with Windows.
func copyToClipboard(s string) error {
	cmd := exec.Command("clip.exe")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run()
}
