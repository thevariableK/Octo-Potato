package main

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestRegisterScheme writes the handler under a throwaway key (not
// Software\Classes, so no real protocol is registered), reads it back,
// and removes it.
func TestRegisterScheme(t *testing.T) {
	path := fmt.Sprintf(`Software\potato-test-%d`, rand.Uint64())
	t.Cleanup(func() { unregisterScheme(registry.CURRENT_USER, path) })

	exe := `C:\Program Files\potato\potato.exe`
	if err := registerScheme(registry.CURRENT_USER, path, exe); err != nil {
		t.Fatal(err)
	}
	got, err := registeredCommand(registry.CURRENT_USER, path)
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
	if err := registerScheme(registry.CURRENT_USER, path, `D:\potato.exe`); err != nil {
		t.Fatal(err)
	}
	if got, _ := registeredCommand(registry.CURRENT_USER, path); got != `"D:\potato.exe" link "%1"` {
		t.Fatalf("after re-register: %q", got)
	}

	// Another tool added a verb; uninstall must still remove everything.
	extra, _, err := registry.CreateKey(registry.CURRENT_USER, path+`\shell\edit\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	extra.Close()

	if err := unregisterScheme(registry.CURRENT_USER, path); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("key still present after unregister: %v", err)
	}
	// Unregistering again is fine.
	if err := unregisterScheme(registry.CURRENT_USER, path); err != nil {
		t.Fatalf("second unregister: %v", err)
	}
}

func TestUnregisterLeavesOtherProgramsHandler(t *testing.T) {
	path := fmt.Sprintf(`Software\potato-test-%d`, rand.Uint64())
	t.Cleanup(func() { deleteKeyTree(registry.CURRENT_USER, path) })
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	other := `"C:\Other\other.exe" "%1"`
	k.SetStringValue("", other)
	k.Close()
	if err := unregisterScheme(registry.CURRENT_USER, path); err == nil {
		t.Fatal("removed another program's handler")
	}
	if got, _ := registeredCommand(registry.CURRENT_USER, path); got != other {
		t.Fatalf("other handler damaged: %q", got)
	}
}

func TestRegisterRejectsQuotedPath(t *testing.T) {
	if err := registerScheme(registry.CURRENT_USER, `Software\potato-test-never`, `C:\a"b\potato.exe`); err == nil {
		t.Fatal("accepted an exe path containing a quote")
	}
}
