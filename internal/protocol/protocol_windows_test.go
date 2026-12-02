//go:build windows

package protocol

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestWindowsRegistrationRoundTrip(t *testing.T) {
	scheme := fmt.Sprintf("potato-test-%d", time.Now().UnixNano())
	exe := `C:\Potato Tools\A User\potato-ui.exe`

	registered, err := Registered(scheme, exe)
	if err != nil {
		t.Fatalf("Registered before create: %v", err)
	}
	if registered {
		t.Fatalf("test scheme %q already registered", scheme)
	}

	if err := Register(scheme, exe); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(func() { _ = deleteKeyTree(registry.CURRENT_USER, classesPath(scheme)) })
	registered, err = Registered(scheme, exe)
	if err != nil {
		t.Fatalf("Registered after create: %v", err)
	}
	if !registered {
		t.Fatal("Registered = false after Register")
	}

	otherExe := `C:\Other\potato-ui.exe`
	registered, err = Registered(scheme, otherExe)
	if err != nil {
		t.Fatalf("Registered other executable: %v", err)
	}
	if registered {
		t.Fatal("Registered = true for a different executable")
	}

	// Another program's handler is left alone, however it got there.
	if err := Unregister(scheme, otherExe); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("Unregister for a different executable = %v, want ErrNotOwner", err)
	}
	registered, err = Registered(scheme, exe)
	if err != nil || !registered {
		t.Fatalf("after refused Unregister: registered = %v, err = %v", registered, err)
	}

	// A subkey left by an earlier handler (the CLI adds DefaultIcon) must
	// not block removal.
	icon, _, err := registry.CreateKey(registry.CURRENT_USER, classesPath(scheme)+`\DefaultIcon`, registry.SET_VALUE)
	if err != nil {
		t.Fatalf("creating subkey: %v", err)
	}
	icon.Close()

	if err := Unregister(scheme, exe); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, classesPath(scheme), registry.QUERY_VALUE)
	if !errors.Is(err, registry.ErrNotExist) {
		if err == nil {
			key.Close()
		}
		t.Fatalf("scheme key still present after Unregister: %v", err)
	}
	if err := Unregister(scheme, exe); err != nil {
		t.Fatalf("Unregister of a missing scheme: %v", err)
	}
	registered, err = Registered(scheme, exe)
	if err != nil {
		t.Fatalf("Registered after unregister: %v", err)
	}
	if registered {
		t.Fatal("Registered = true after Unregister")
	}
}
