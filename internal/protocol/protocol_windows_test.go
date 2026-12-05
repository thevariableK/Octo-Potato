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
	t.Cleanup(func() { _ = deleteKeyTree(registry.CURRENT_USER, ClassesPath(scheme)) })
	// Simulate a stale COM DelegateExecute value from a prior handler; a
	// fresh Register must remove it so Windows uses our (Default) command.
	if k, err := registry.OpenKey(registry.CURRENT_USER, ClassesPath(scheme)+`\shell\open\command`, registry.SET_VALUE); err != nil {
		t.Fatalf("open command key: %v", err)
	} else {
		if err := k.SetStringValue("DelegateExecute", "{11111111-1111-1111-1111-111111111111}"); err != nil {
			k.Close()
			t.Fatalf("set DelegateExecute: %v", err)
		}
		k.Close()
	}
	if err := Register(scheme, exe); err != nil {
		t.Fatalf("Register over DelegateExecute: %v", err)
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, ClassesPath(scheme)+`\shell\open\command`, registry.QUERY_VALUE); err != nil {
		t.Fatalf("open command key after Register: %v", err)
	} else {
		_, _, derr := k.GetStringValue("DelegateExecute")
		k.Close()
		if !errors.Is(derr, registry.ErrNotExist) {
			t.Fatalf("DelegateExecute still present after Register: %v", derr)
		}
	}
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

	// The CLI takes the links over; the companion can see that, and its
	// Disable leaves the CLI's handler in place.
	cli := Handler{Exe: `C:\Potato Tools\potato.exe`, Verb: "link"}
	if err := RegisterAt(ClassesPath(scheme), cli); err != nil {
		t.Fatalf("RegisterAt: %v", err)
	}
	if command, err := Command(scheme); err != nil || !IsCLICommand(command) {
		t.Fatalf("Command = %q, %v; want the CLI's", command, err)
	}
	if err := Unregister(scheme, exe); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("companion Unregister over the CLI's handler = %v, want ErrNotOwner", err)
	}
	if command, _ := Command(scheme); command != cli.Command() {
		t.Fatalf("CLI handler damaged: %q", command)
	}
	if err := Register(scheme, exe); err != nil {
		t.Fatalf("Register again: %v", err)
	}

	if command, mine, err := Holder(scheme, exe); err != nil || !mine || command != CommandLine(exe) {
		t.Fatalf("Holder = %q, %v, %v", command, mine, err)
	}
	if _, mine, err := Holder(scheme, otherExe); err != nil || mine {
		t.Fatalf("Holder for a different executable: mine = %v, err = %v", mine, err)
	}
	if err := UnregisterAt("Software", func(string) bool { return true }); err == nil {
		t.Fatal("UnregisterAt accepted a top-level key")
	}

	// A subkey left by an earlier handler (the CLI adds DefaultIcon) must
	// not block removal.
	icon, _, err := registry.CreateKey(registry.CURRENT_USER, ClassesPath(scheme)+`\DefaultIcon`, registry.SET_VALUE)
	if err != nil {
		t.Fatalf("creating subkey: %v", err)
	}
	icon.Close()

	if err := Unregister(scheme, exe); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, ClassesPath(scheme), registry.QUERY_VALUE)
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
