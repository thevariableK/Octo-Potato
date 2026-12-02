package main

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"

	"github.com/thevariableK/Octo-Potato/internal/protocol"
)

// TestRegisterScheme writes the handler under a throwaway key (not
// Software\Classes, so no real protocol is registered), reads it back,
// and removes it.
func TestRegisterScheme(t *testing.T) {
	path := fmt.Sprintf(`Software\potato-test-%d`, rand.Uint64())
	t.Cleanup(func() { unregisterScheme(path) })

	exe := `C:\Program Files\potato\potato.exe`
	if err := registerScheme(path, exe); err != nil {
		t.Fatal(err)
	}
	got, err := registeredCommand(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"C:\Program Files\potato\potato.exe" link "%1"`; got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.GetStringValue("URL Protocol"); err != nil {
		t.Errorf("URL Protocol value missing: %v", err)
	}
	k.Close()

	// Re-registering (e.g. after moving the exe) overwrites cleanly.
	if err := registerScheme(path, `D:\potato.exe`); err != nil {
		t.Fatal(err)
	}
	if got, _ := registeredCommand(path); got != `"D:\potato.exe" link "%1"` {
		t.Fatalf("after re-register: %q", got)
	}

	// Another tool added a verb; uninstall must still remove everything.
	extra, _, err := registry.CreateKey(registry.CURRENT_USER, path+`\shell\edit\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	extra.Close()

	if err := unregisterScheme(path); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("key still present after unregister: %v", err)
	}
	// Unregistering again is fine.
	if err := unregisterScheme(path); err != nil {
		t.Fatalf("second unregister: %v", err)
	}
}

func TestUnregisterLeavesOtherProgramsHandler(t *testing.T) {
	path := fmt.Sprintf(`Software\potato-test-%d`, rand.Uint64())
	t.Cleanup(func() { protocol.UnregisterAt(path, func(string) bool { return true }) })
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	other := `"C:\Other\other.exe" "%1"`
	k.SetStringValue("", other)
	k.Close()
	if err := unregisterScheme(path); err == nil {
		t.Fatal("removed another program's handler")
	}
	if got, _ := registeredCommand(path); got != other {
		t.Fatalf("other handler damaged: %q", got)
	}
}

// registeredCommand returns the command a clicked link runs at path.
func registeredCommand(path string) (string, error) {
	cmd, _, err := protocol.CommandAt(path)
	return cmd, err
}

// The companion's handler is recognized and left for the companion to
// remove, with a message saying where to do that.
func TestUninstallLeavesCompanionHandler(t *testing.T) {
	path := fmt.Sprintf(`Software\potato-test-%d`, rand.Uint64())
	t.Cleanup(func() { protocol.UnregisterAt(path, func(string) bool { return true }) })
	ui := protocol.Handler{Exe: `C:\Potato Tools\potato-ui.exe`}
	if err := protocol.RegisterAt(path, ui); err != nil {
		t.Fatal(err)
	}
	err := unregisterScheme(path)
	if err == nil || !strings.Contains(err.Error(), "Disable") {
		t.Fatalf("unregisterScheme over the companion's handler = %v", err)
	}
	if got, _ := registeredCommand(path); got != ui.Command() {
		t.Fatalf("companion handler damaged: %q", got)
	}
	// And the CLI's own install over it works, as README describes.
	if err := registerScheme(path, `C:\Potato Tools\potato.exe`); err != nil {
		t.Fatal(err)
	}
	if err := unregisterScheme(path); err != nil {
		t.Fatalf("unregisterScheme after install: %v", err)
	}
}

func TestRegisterRejectsQuotedPath(t *testing.T) {
	if err := registerScheme(`Software\potato-test-never`, `C:\a"b\potato.exe`); err == nil {
		t.Fatal("accepted an exe path containing a quote")
	}
}
