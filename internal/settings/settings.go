// Package settings persists potato-ui user preferences.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	ThemeDitherfield = "ditherfield"
	ThemeEmber       = "ember"
	ThemeDark        = "dark"
	ThemeRetro95     = "retro95"
)

// Settings are the user preferences persisted by potato-ui.
type Settings struct {
	Theme string `json:"theme"`
	// HostShare is the saved share Start hosting starts; "" is the
	// default identity.
	HostShare string `json:"hostShare,omitempty"`
}

// Default returns the first-run settings.
func Default() Settings {
	return Settings{Theme: ThemeDitherfield}
}

// ValidTheme reports whether theme is one of the shipped theme identifiers.
func ValidTheme(theme string) bool {
	switch theme {
	case ThemeDitherfield, ThemeEmber, ThemeDark, ThemeRetro95:
		return true
	default:
		return false
	}
}

// DefaultPath returns the default settings file path.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "potato", "settings.json"), nil
}

// Load reads settings from path. Missing files return defaults. Corrupt or
// invalid files return defaults together with an error so callers can surface
// the problem without preventing startup.
func Load(path string) (Settings, error) {
	if path == "" {
		return Default(), errors.New("settings path is unavailable")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Default(), err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return Default(), fmt.Errorf("reading %s: %w", path, err)
	}
	if s.Theme == "" {
		s.Theme = ThemeDitherfield
	}
	if !ValidTheme(s.Theme) {
		// The rest still holds: keep the share to host.
		d := Default()
		d.HostShare = s.HostShare
		return d, fmt.Errorf("reading %s: invalid theme %q", path, s.Theme)
	}
	return s, nil
}

// Save writes settings atomically: the theme, and the host share unless
// it is the default. Fields in the existing file that this version
// doesn't know are kept, so an older build can't erase a newer build's
// settings.
func Save(path string, s Settings) error {
	if path == "" {
		return errors.New("settings path is unavailable")
	}
	if !ValidTheme(s.Theme) {
		return fmt.Errorf("invalid theme %q", s.Theme)
	}
	fields := map[string]json.RawMessage{}
	if old, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(old, &fields) != nil || fields == nil {
			fields = map[string]json.RawMessage{}
		}
	}
	theme, err := json.Marshal(s.Theme)
	if err != nil {
		return err
	}
	fields["theme"] = theme
	delete(fields, "hostShare")
	if s.HostShare != "" {
		share, err := json.Marshal(s.HostShare)
		if err != nil {
			return err
		}
		fields["hostShare"] = share
	}
	b, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
