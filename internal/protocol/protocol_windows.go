//go:build windows

package protocol

import (
	"errors"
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

// Unregister removes scheme's current-user registration. A missing scheme is
// already unregistered and therefore not an error.
func Unregister(scheme string) error {
	scheme, err := normalizeScheme(scheme)
	if err != nil {
		return err
	}
	base := classesPath(scheme)
	for _, path := range []string{
		base + `\shell\open\command`,
		base + `\shell\open`,
		base + `\shell`,
		base,
	} {
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	return nil
}
