//go:build windows

package dllsearch

import "golang.org/x/sys/windows"

// EarlyLoaded lists the DLLs, of those checked, that were loaded before
// this package's init ran, which would make it too late for them. Tests
// check it is empty.
var EarlyLoaded []string

func init() {
	for _, name := range []string{"uxtheme.dll", "dwmapi.dll", "gdiplus.dll", "shcore.dll", "winbrand.dll"} {
		var h windows.Handle
		if windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, windows.StringToUTF16Ptr(name), &h) == nil {
			EarlyLoaded = append(EarlyLoaded, name)
		}
	}
	windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
}
