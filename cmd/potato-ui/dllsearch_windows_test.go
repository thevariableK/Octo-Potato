//go:build windows

package main

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/thevariableK/Octo-Potato/internal/dllsearch"
)

// DLLs are restricted to System32 before Wails loads any by name.
func TestDLLSearchFirst(t *testing.T) {
	if len(dllsearch.EarlyLoaded) > 0 {
		t.Fatalf("loaded before the DLL search was restricted: %v", dllsearch.EarlyLoaded)
	}
	// Wails loads uxtheme.dll in its init, so it is loaded by now: the
	// check above saw the state before Wails ran.
	var h windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, windows.StringToUTF16Ptr("uxtheme.dll"), &h); err != nil {
		t.Skipf("uxtheme.dll isn't loaded (%v), so the order can't be checked", err)
	}
	path := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetModuleFileName(h, &path[0], uint32(len(path)))
	if err != nil {
		t.Fatal(err)
	}
	sys, _ := windows.GetSystemDirectory()
	if got := windows.UTF16ToString(path[:n]); !equalFoldPrefix(got, sys) {
		t.Fatalf("uxtheme.dll came from %s, not System32", got)
	}
}

func equalFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
