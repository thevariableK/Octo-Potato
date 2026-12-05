package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultTheme(t *testing.T) {
	got := Default()
	if got.Theme != ThemeDitherfield {
		t.Fatalf("Default().Theme = %q, want %q", got.Theme, ThemeDitherfield)
	}
}

func TestValidTheme(t *testing.T) {
	for _, theme := range []string{ThemeDitherfield, ThemeEmber, ThemeDark, ThemeRetro95} {
		if !ValidTheme(theme) {
			t.Errorf("ValidTheme(%q) = false", theme)
		}
	}
	for _, theme := range []string{"", "sunset", "DITHERFIELD", "retro"} {
		if ValidTheme(theme) {
			t.Errorf("ValidTheme(%q) = true", theme)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	want := Settings{Theme: ThemeRetro95}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got != want {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if got != Default() {
		t.Fatalf("Load missing = %+v, want %+v", got, Default())
	}
}

func TestLoadCorruptReturnsDefaultAndError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err == nil {
		t.Fatal("Load corrupt succeeded")
	}
	if got != Default() {
		t.Fatalf("Load corrupt = %+v, want default %+v", got, Default())
	}
}

func TestLoadInvalidThemeReturnsDefaultAndError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"sunset","hostShare":"raid"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err == nil {
		t.Fatal("Load invalid theme succeeded")
	}
	want := Default()
	want.HostShare = "raid"
	if got != want {
		t.Fatalf("Load invalid theme = %+v, want %+v (the default theme, the share kept)", got, want)
	}
}

func TestSaveRejectsInvalidTheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, Settings{Theme: "sunset"}); err == nil {
		t.Fatal("Save invalid theme succeeded")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid Save created file, stat err = %v", err)
	}
}

func TestDefaultPath(t *testing.T) {
	path, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if !strings.Contains(path, "potato") || filepath.Base(path) != "settings.json" {
		t.Fatalf("DefaultPath = %q", path)
	}
}

func TestSaveKeepsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark","later":{"a":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Settings{Theme: ThemeEmber}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"later"`) || !strings.Contains(string(b), `"a": 1`) {
		t.Fatalf("unknown field lost: %s", b)
	}
	got, err := Load(path)
	if err != nil || got.Theme != ThemeEmber {
		t.Fatalf("Load = %+v, %v", got, err)
	}
}

func TestHostShareRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, Settings{Theme: ThemeEmber, HostShare: "movies"}); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || got != (Settings{Theme: ThemeEmber, HostShare: "movies"}) {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	// Back to the default identity: the field goes.
	if err := Save(path, Settings{Theme: ThemeEmber}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "hostShare") {
		t.Errorf("default identity still saved: %s", b)
	}
}

func TestEmptyPath(t *testing.T) {
	if _, err := Load(""); err == nil {
		t.Fatal("Load with no path succeeded")
	}
	if err := Save("", Default()); err == nil {
		t.Fatal("Save with no path succeeded")
	}
}

func TestSaveOverNonObjectFile(t *testing.T) {
	for _, old := range []string{"null", "[]", `"x"`, ""} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Save(path, Settings{Theme: ThemeDark}); err != nil {
			t.Fatalf("Save over %q: %v", old, err)
		}
		if got, err := Load(path); err != nil || got.Theme != ThemeDark {
			t.Fatalf("Load after saving over %q = %+v, %v", old, got, err)
		}
	}
}
