//go:build windows

package main

import "golang.org/x/sys/windows"

// Windows looks for a DLL loaded by name in the program's own folder
// first, and potato-ui.exe is often run from Downloads, where a web page can save a
// DLL of its own. Load DLLs only from System32 (or by full path), before
// anything loads one by name.
func init() {
	windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
}
