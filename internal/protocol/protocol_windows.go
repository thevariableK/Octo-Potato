//go:build windows

package protocol

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// RegisterAt writes h as the link handler at path in the current user's
// hive, replacing whatever command was there.
func RegisterAt(path string, h Handler) error {
	if err := validHandlerPath(path); err != nil {
		return err
	}
	if err := h.validate(); err != nil {
		return err
	}
	set := func(sub, name, val string) error {
		p := path
		if sub != "" {
			p += `\` + sub
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, p, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("registering link handler: %w", err)
		}
		defer k.Close()
		return k.SetStringValue(name, val)
	}
	for _, v := range []struct{ sub, name, val string }{
		{"", "", "URL:potato invite"},
		{"", "URL Protocol", ""},
		{"DefaultIcon", "", `"` + h.Exe + `",0`},
		{`shell\open\command`, "", h.Command()},
	} {
		if err := set(v.sub, v.name, v.val); err != nil {
			return err
		}
	}
	// Windows prefers DelegateExecute over (Default) when launching a URL
	// handler; remove any stale value left by a prior handler.
	if k, err := registry.OpenKey(registry.CURRENT_USER, path+`\shell\open\command`, registry.SET_VALUE); err == nil {
		_ = k.DeleteValue("DelegateExecute")
		k.Close()
	}
	return nil
}

// CommandAt returns the command a clicked link runs for the handler at
// path. exists reports whether the handler key is there at all; it can be
// there with no command.
func CommandAt(path string) (command string, exists bool, err error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	k.Close()
	k, err = registry.OpenKey(registry.CURRENT_USER, path+`\shell\open\command`, registry.QUERY_VALUE)
	if err == nil {
		command, _, err = k.GetStringValue("")
		k.Close()
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return "", true, err
	}
	return command, true, nil
}

// UnregisterAt removes the handler at path, with any subkeys added later,
// if owns accepts the command registered there now. Otherwise the handler
// is left alone and the error wraps ErrNotOwner. A missing handler is fine.
func UnregisterAt(path string, owns func(command string) bool) error {
	if err := validHandlerPath(path); err != nil {
		return err
	}
	command, exists, err := CommandAt(path)
	if err != nil {
		return fmt.Errorf("checking link handler: %w", err)
	}
	if !exists {
		return nil
	}
	if !owns(command) {
		return fmt.Errorf("%w (%q); not removing it", ErrNotOwner, command)
	}
	if err := deleteKeyTree(registry.CURRENT_USER, path); err != nil {
		return fmt.Errorf("removing link handler: %w", err)
	}
	return nil
}

// deleteKeyTree deletes path and everything under it: a registry key that
// has subkeys can't be deleted directly.
func deleteKeyTree(root registry.Key, path string) error {
	key, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	names, err := key.ReadSubKeyNames(-1)
	key.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := deleteKeyTree(root, path+`\`+name); err != nil {
			return err
		}
	}
	if err := registry.DeleteKey(root, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
