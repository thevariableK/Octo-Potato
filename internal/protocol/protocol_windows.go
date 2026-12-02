//go:build windows

package protocol

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func classesPath(scheme string) string {
	return `Software\Classes\` + scheme
}

// Register registers scheme for the current user only; no administrator
// rights are required.
func Register(scheme, exePath string) error {
	scheme, err := validateRegistration(scheme, exePath)
	if err != nil {
		return err
	}
	base := classesPath(scheme)
	key, _, err := registry.CreateKey(registry.CURRENT_USER, base, registry.SET_VALUE)
	if err != nil {
		return err
	}
	if err := key.SetStringValue("", "URL:Potato invite"); err != nil {
		key.Close()
		return err
	}
	if err := key.SetStringValue("URL Protocol", ""); err != nil {
		key.Close()
		return err
	}
	if err := key.Close(); err != nil {
		return err
	}

	command, _, err := registry.CreateKey(registry.CURRENT_USER, base+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer command.Close()
	return command.SetStringValue("", CommandLine(exePath))
}

// Registered reports whether scheme points at exePath for the current user.
func Registered(scheme, exePath string) (bool, error) {
	scheme, err := validateRegistration(scheme, exePath)
	if err != nil {
		return false, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, classesPath(scheme)+`\shell\open\command`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	command, _, err := key.GetStringValue("")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.EqualFold(command, CommandLine(exePath)), nil
}

// Unregister removes scheme's current-user registration, with any subkeys,
// but only while it still points at exePath. The registry is read at the
// moment of the call: a handler another program has registered since (the
// potato CLI's `potato install`, say) is left alone and reported as
// ErrNotOwner. A missing scheme is already unregistered and not an error.
func Unregister(scheme, exePath string) error {
	scheme, err := validateRegistration(scheme, exePath)
	if err != nil {
		return err
	}
	base := classesPath(scheme)
	key, err := registry.OpenKey(registry.CURRENT_USER, base, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	key.Close()

	command := ""
	key, err = registry.OpenKey(registry.CURRENT_USER, base+`\shell\open\command`, registry.QUERY_VALUE)
	if err == nil {
		command, _, err = key.GetStringValue("")
		key.Close()
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if !strings.EqualFold(command, CommandLine(exePath)) {
		return fmt.Errorf("%w (%q); not removing it", ErrNotOwner, command)
	}
	return deleteKeyTree(registry.CURRENT_USER, base)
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
