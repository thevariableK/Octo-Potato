// Package dllsearch makes a Windows program load DLLs only from System32
// (or by full path). Windows otherwise looks in the program's own folder
// first for a DLL loaded by name, and potato is often run from Downloads,
// where a web page can save a DLL of its own.
//
// Import it for its side effect, from main:
//
//	import _ "github.com/thevariableK/Octo-Potato/internal/dllsearch"
//
// Go initializes packages in import path order once their dependencies
// are, so this package's init runs before that of any package sorting
// after it, Wails' among them (which loads uxtheme.dll by name in its
// init). Keep its path sorting early, and its only dependency
// golang.org/x/sys/windows.
package dllsearch
