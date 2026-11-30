//go:build !windows

package launcher

// CanDetectRunning is whether Running can see the launcher here. Off
// Windows the SPT launcher runs under Proton/Wine and isn't visible by its
// Windows name.
const CanDetectRunning = false

// Running always reports false where CanDetectRunning is false; callers
// must make sure the launcher is closed some other way.
func Running() (bool, error) { return false, nil }
