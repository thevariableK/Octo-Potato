//go:build !windows

package launcher

// Running always reports false off Windows, where the SPT launcher runs
// under Proton/Wine and isn't visible by its Windows name. Close it before
// letting potato edit its settings.
func Running() (bool, error) { return false, nil }
