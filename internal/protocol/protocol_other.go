//go:build !windows

package protocol

// Register is unsupported outside Windows in this version.
func Register(scheme, exePath string) error {
	if _, err := validateRegistration(scheme, exePath); err != nil {
		return err
	}
	return ErrUnsupported
}

// Registered is unsupported outside Windows in this version.
func Registered(scheme, exePath string) (bool, error) {
	if _, err := validateRegistration(scheme, exePath); err != nil {
		return false, err
	}
	return false, ErrUnsupported
}

// Unregister is unsupported outside Windows in this version.
func Unregister(scheme, exePath string) error {
	if _, err := validateRegistration(scheme, exePath); err != nil {
		return err
	}
	return ErrUnsupported
}
