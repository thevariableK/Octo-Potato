package main

import "runtime/debug"

// version is set at build time by the release and CI workflows
// (-ldflags "-X main.version=..."). Local builds leave it empty.
var version string

// buildVersion is the version to report: the stamped one, or for local
// builds "dev" plus the commit Go recorded, if any.
func buildVersion() string {
	if version != "" {
		return version
	}
	v := "dev"
	if bi, ok := debug.ReadBuildInfo(); ok {
		var rev, dirty string
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "-dirty"
				}
			}
		}
		if len(rev) > 12 {
			rev = rev[:12]
		}
		if rev != "" {
			v += " (" + rev + dirty + ")"
		}
	}
	return v
}
