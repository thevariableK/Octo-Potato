//go:build !windows

package protocol

// RegisterAt is unsupported outside Windows in this version.
func RegisterAt(path string, h Handler) error {
	if err := h.validate(); err != nil {
		return err
	}
	return ErrUnsupported
}

// CommandAt is unsupported outside Windows in this version.
func CommandAt(path string) (command string, exists bool, err error) {
	return "", false, ErrUnsupported
}

// UnregisterAt is unsupported outside Windows in this version.
func UnregisterAt(path string, owns func(command string) bool) error {
	return ErrUnsupported
}
