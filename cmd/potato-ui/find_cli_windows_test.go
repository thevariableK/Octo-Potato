//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only potato.exe is taken for the CLI on Windows: a potato.cmd on PATH
// would run through cmd.exe.
func TestFindPotatoCLI(t *testing.T) {
	path := t.TempDir()
	os.WriteFile(filepath.Join(path, "potato.cmd"), []byte("@echo off\r\n"), 0o700)
	t.Setenv("PATH", path)
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	ui := filepath.Join(t.TempDir(), "potato-ui.exe")
	os.WriteFile(filepath.Join(path, "potato.exe.cmd"), []byte("@echo off\r\n"), 0o700)
	if got := findPotatoCLI(ui); got != "potato.exe" {
		t.Fatalf("found %q; a .cmd must not be used", got)
	}
	cmd := cliCommand(t.Context(), filepath.Join(path, "potato.exe.cmd"))
	if cmd.Err == nil {
		t.Fatal("cliCommand would run a .cmd")
	}
	os.WriteFile(filepath.Join(path, "potato.exe"), []byte("MZ"), 0o700)
	if got := findPotatoCLI(ui); !strings.EqualFold(got, filepath.Join(path, "potato.exe")) {
		t.Fatalf("found %q on PATH", got)
	}
	beside := filepath.Join(filepath.Dir(ui), "potato.exe")
	os.WriteFile(beside, []byte("MZ"), 0o700)
	if got := findPotatoCLI(ui); got != beside {
		t.Fatalf("found %q, want the one beside the window", got)
	}
}
