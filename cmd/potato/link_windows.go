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

// ownsScheme reports whether the handler at path is potato's (any potato
// exe path), so uninstall never removes another program's handler.
func ownsScheme(root registry.Key, path string) (exists, ours bool, err error) {
	cmd, err := registeredCommand(root, path)
	if errors.Is(err, registry.ErrNotExist) {
		// No command; is the scheme key there at all?
		k, kerr := registry.OpenKey(root, path, registry.QUERY_VALUE)
		if errors.Is(kerr, registry.ErrNotExist) {
			return false, false, nil
		}
		if kerr != nil {
			return false, false, kerr
		}
		k.Close()
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, strings.HasSuffix(strings.ToLower(cmd), `\potato.exe" link "%1"`), nil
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

// unregisterScheme removes potato's handler at path, including any subkeys
// added later. It refuses if the handler belongs to another program, and a
// missing handler is fine.
func unregisterScheme(root registry.Key, path string) error {
	exists, ours, err := ownsScheme(root, path)
	if err != nil {
		return fmt.Errorf("checking link handler: %w", err)
	}
	if !exists {
		return nil
	}
	if !ours {
		cmd, _ := registeredCommand(root, path)
		return fmt.Errorf("potato:// links are handled by another program (%q); not removing it", cmd)
	}
	if err := deleteKeyTree(root, path); err != nil {
		return fmt.Errorf("removing link handler: %w", err)
	}
	return nil
}

// deleteKeyTree deletes path and everything under it (registry keys with
// subkeys can't be deleted directly).
func deleteKeyTree(root registry.Key, path string) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	subs, err := k.ReadSubKeyNames(-1)
	k.Close()
	if err != nil {
		return err
	}
	for _, sub := range subs {
		if err := deleteKeyTree(root, path+`\`+sub); err != nil {
			return err
		}
	}
	if err := registry.DeleteKey(root, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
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
