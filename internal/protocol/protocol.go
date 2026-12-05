// Package protocol manages user-scope potato:// URI registration. The potato
// CLI and the potato-ui companion both register through it, so each
// recognizes the other's handler and neither removes one it doesn't own.
package protocol

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnsupported is returned on platforms without URI registration support.
var ErrUnsupported = errors.New("protocol registration is not supported on this platform")

// ErrNotOwner is returned when the scheme is registered to another program,
// which is then left untouched.
var ErrNotOwner = errors.New("links are handled by another program")

var schemePattern = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)

// Handler is one program's way of opening a clicked link.
type Handler struct {
	// Exe is the program's full path.
	Exe string
	// Verb, if set, is the subcommand placed before the link: the CLI is
	// started as `potato link <url>`, the companion as `potato-ui <url>`.
	Verb string
}

// Command returns the shell command Windows runs for a clicked link. %1 is
// quoted so a link can't split into extra arguments.
func (h Handler) Command() string {
	if h.Verb == "" {
		return `"` + h.Exe + `" "%1"`
	}
	return `"` + h.Exe + `" ` + h.Verb + ` "%1"`
}

func (h Handler) validate() error {
	if strings.TrimSpace(h.Exe) == "" {
		return errors.New("executable path is empty")
	}
	if strings.ContainsRune(h.Exe, '"') {
		// A quote would end the quoted path in the shell command early.
		return fmt.Errorf("can't register %q: path contains a quote", h.Exe)
	}
	if strings.ContainsAny(h.Verb, "\" \t%") {
		return fmt.Errorf("invalid handler verb %q", h.Verb)
	}
	return nil
}

// CommandLine returns the companion's shell open command for exePath.
func CommandLine(exePath string) string {
	return Handler{Exe: exePath}.Command()
}

// IsCLICommand reports whether command is a `potato install` registration,
// wherever that potato.exe is. The CLI treats any of them as its own, so
// `potato uninstall` still works after potato.exe has moved.
func IsCLICommand(command string) bool {
	return isSingleQuotedCommand(command, `\potato.exe" link "%1"`)
}

// IsCompanionCommand reports whether command opens links in a potato-ui
// companion window, wherever that potato-ui.exe is.
func IsCompanionCommand(command string) bool {
	return isSingleQuotedCommand(command, `\potato-ui.exe" "%1"`)
}

// isSingleQuotedCommand verifies command has the exact shape produced by
// Handler.Command: a single quoted executable path ending in suffix, with
// no embedded quotes that could wrap another program around it.
func isSingleQuotedCommand(command, suffix string) bool {
	return strings.HasPrefix(command, `"`) &&
		strings.HasSuffix(strings.ToLower(command), suffix) &&
		strings.Count(command, `"`) == 4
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

// ClassesPath returns the registry path, under the current user's hive,
// where scheme's handler lives. That hive needs no administrator rights
// and affects only the current user.
func ClassesPath(scheme string) string {
	return `Software\Classes\` + scheme
}

// Register makes the companion at exePath the current user's handler for
// scheme.
func Register(scheme, exePath string) error {
	scheme, err := normalizeScheme(scheme)
	if err != nil {
		return err
	}
	return RegisterAt(ClassesPath(scheme), Handler{Exe: exePath})
}

// Command returns the command a clicked scheme link currently runs, or ""
// when nothing usable is registered.
func Command(scheme string) (string, error) {
	scheme, err := normalizeScheme(scheme)
	if err != nil {
		return "", err
	}
	command, _, err := CommandAt(ClassesPath(scheme))
	return command, err
}

// Holder returns the command a clicked scheme link runs now ("" if none)
// and whether it is the companion at exePath, both from one read of the
// registry so the two can't disagree.
func Holder(scheme, exePath string) (command string, mine bool, err error) {
	h := Handler{Exe: exePath}
	if err := h.validate(); err != nil {
		return "", false, err
	}
	command, err = Command(scheme)
	if err != nil {
		return "", false, err
	}
	return command, strings.EqualFold(command, h.Command()), nil
}

// Registered reports whether scheme points at the companion at exePath.
func Registered(scheme, exePath string) (bool, error) {
	_, mine, err := Holder(scheme, exePath)
	return mine, err
}

// validHandlerPath guards the recursive delete in UnregisterAt: the path
// must name a key at least one level below a hive's top-level key.
func validHandlerPath(path string) error {
	parts := strings.Split(path, `\`)
	if len(parts) < 2 {
		return fmt.Errorf("invalid link handler path %q", path)
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("invalid link handler path %q", path)
		}
	}
	return nil
}

// Unregister removes scheme's registration, but only while it still points
// at the companion at exePath. The registry is read at the moment of the
// call: a handler another program has registered since (the CLI's `potato
// install`, say) is left alone and reported as ErrNotOwner. A missing
// scheme is already unregistered and not an error.
func Unregister(scheme, exePath string) error {
	scheme, err := normalizeScheme(scheme)
	if err != nil {
		return err
	}
	h := Handler{Exe: exePath}
	if err := h.validate(); err != nil {
		return err
	}
	return UnregisterAt(ClassesPath(scheme), func(command string) bool {
		return strings.EqualFold(command, h.Command())
	})
}
