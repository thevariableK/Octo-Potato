// Package protocol manages user-scope potato:// URI registration.
package protocol

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnsupported is returned on platforms without URI registration support.
var ErrUnsupported = errors.New("protocol registration is not supported on this platform")

var schemePattern = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)

// CommandLine returns the Windows shell open command for exePath.
func CommandLine(exePath string) string {
	return `"` + exePath + `" "%1"`
}

// InviteFromArgs returns the first argument for scheme, tolerating quotes that
// may survive a shell-open invocation.
func InviteFromArgs(args []string, scheme string) string {
	prefix := strings.ToLower(scheme) + "://"
	for _, arg := range args {
		arg = strings.Trim(strings.TrimSpace(arg), `"'`)
		if strings.HasPrefix(strings.ToLower(arg), prefix) {
			return arg
		}
	}
	return ""
}

func normalizeScheme(scheme string) (string, error) {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if !schemePattern.MatchString(scheme) {
		return "", fmt.Errorf("invalid URI scheme %q", scheme)
	}
	return scheme, nil
}

func validateRegistration(scheme, exePath string) (string, error) {
	scheme, err := normalizeScheme(scheme)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(exePath) == "" {
		return "", errors.New("executable path is empty")
	}
	return scheme, nil
}
