package launcher

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CanDetectRunning is whether Running can see the launcher here.
const CanDetectRunning = true

// Running reports whether the SPT launcher is running for any user on this
// machine. While it runs, edits to its settings would be overwritten.
func Running() (bool, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), ProcessName) {
			return true, nil
		}
	}
	if err == windows.ERROR_NO_MORE_FILES {
		return false, nil
	}
	return false, err
}
