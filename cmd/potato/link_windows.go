package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/thevariableK/literate-octo-potato/internal/invite"
)

// linkKeyPath is where per-user URL handlers live. HKCU needs no admin
// rights and affects only the current user.
var linkKeyPath = `Software\Classes\` + invite.Scheme

func installLinkHandler(exe string) error {
	return registerScheme(registry.CURRENT_USER, linkKeyPath, exe)
}

func uninstallLinkHandler() error {
	return unregisterScheme(registry.CURRENT_USER, linkKeyPath)
}

// linkCommand is the command line Windows runs for a clicked link. %1 is
// quoted so a link can't split into extra arguments.
func linkCommand(exe string) string {
	return `"` + exe + `" link "%1"`
}

func registerScheme(root registry.Key, path, exe string) error {
	if strings.ContainsRune(exe, '"') {
		return fmt.Errorf("can't register %q: path contains a quote", exe)
	}
	set := func(sub, name, val string) error {
		p := path
		if sub != "" {
			p += `\` + sub
		}
		k, _, err := registry.CreateKey(root, p, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("registering link handler: %w", err)
		}
		defer k.Close()
		return k.SetStringValue(name, val)
	}
	for _, v := range []struct{ sub, name, val string }{
		{"", "", "URL:potato invite"},
		{"", "URL Protocol", ""},
		{"DefaultIcon", "", `"` + exe + `",0`},
		{`shell\open\command`, "", linkCommand(exe)},
	} {
		if err := set(v.sub, v.name, v.val); err != nil {
			return err
		}
	}
	return nil
}

// unregisterScheme deletes the handler's keys, deepest first (registry
// keys with subkeys can't be deleted). Missing keys are fine.
func unregisterScheme(root registry.Key, path string) error {
	for _, sub := range []string{`shell\open\command`, `shell\open`, `shell`, `DefaultIcon`, ``} {
		p := path
		if sub != "" {
			p += `\` + sub
		}
		if err := registry.DeleteKey(root, p); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("removing link handler: %w", err)
		}
	}
	return nil
}

// registeredCommand returns the command a clicked link currently runs.
func registeredCommand(root registry.Key, path string) (string, error) {
	k, err := registry.OpenKey(root, path+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	return v, err
}

// copyToClipboard uses clip.exe, which ships with Windows.
func copyToClipboard(s string) error {
	cmd := exec.Command("clip.exe")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run()
}
