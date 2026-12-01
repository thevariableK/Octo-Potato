//go:build windows

package protocol

import (
	"fmt"
	"testing"
	"time"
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
	t.Cleanup(func() { _ = Unregister(scheme) })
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

	if err := Unregister(scheme); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	registered, err = Registered(scheme, exe)
	if err != nil {
		t.Fatalf("Registered after unregister: %v", err)
	}
	if registered {
		t.Fatal("Registered = true after Unregister")
	}
}
