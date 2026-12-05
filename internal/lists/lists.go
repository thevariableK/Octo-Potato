// Package lists is the shape of `potato shares -json` and `potato launch
// list -json`, which the CLI writes and the companion reads, so the two
// can't drift apart.
//
// The share list holds paths into the user's home folder: a reader must
// keep it out of logs people might share.
package lists

import "github.com/thevariableK/Octo-Potato/internal/stream"

// Schema versions the JSON that `potato apps -json` and `potato shares
// -json` print. Fields may be added within a version; a change that
// removes or redefines one needs a new version.
const Schema = 1

// Shares is `potato shares -json`.
type Shares struct {
	Schema int     `json:"schema"`
	Shares []Share `json:"shares"`
	// Adoption is an unfinished `potato share adopt`, or null.
	Adoption *Adoption `json:"adoption"`
	// Adopted, when set, is where the default identity moved: plain
	// `potato host` is refused with identity-adopted.
	Adopted *stream.IdentityAdopted `json:"adopted,omitempty"`
}

// Share statuses.
const (
	StatusRunning = "running"
	StatusStopped = "stopped"
	StatusUnknown = "unknown"
)

// Share is one row of `potato shares`, and of its JSON form.
type Share struct {
	// Name is the share's name, started with `potato host -share <name>`.
	// The default identity has Default set and Name "": plain `potato
	// host`, with no -share, starts it.
	Name    string `json:"name"`
	Default bool   `json:"default"`
	// KeyFile, FriendsFile and RecordFile are the share's identity, guest
	// list and service record, for showing to the user. The default
	// identity's files sit in the config folder beside every other
	// share's, so there is deliberately no folder to act on.
	KeyFile     string `json:"keyFile"`
	FriendsFile string `json:"friendsFile"`
	RecordFile  string `json:"recordFile"`
	// Status is "running", "stopped" or "unknown".
	Status string `json:"status"`
	// Record is what the share last shared; null when nothing is recorded
	// yet or the record can't be read (see RecordError).
	Record *stream.Service `json:"record"`
	// RecordError is a stable code for an unreadable record:
	// record-invalid, record-too-new, or error for anything else; "" when
	// the record was read or doesn't exist yet.
	RecordError string `json:"recordError"`
	// Friends counts approved friends: 0 when there is no guest list yet,
	// null when it exists but can't be read.
	Friends *int `json:"friends"`
}

// Adoption is an unfinished adoption.
type Adoption struct {
	// Name is the destination share, or "" when the intent is damaged.
	Name string `json:"name"`
	// Error is the refusal code starts get meanwhile.
	Error string `json:"error"`
}

// Launches is `potato launch list -json`: the catalog apps potato can
// start for a friend, and the executable each would run.
type Launches struct {
	Schema int      `json:"schema"`
	Apps   []Launch `json:"apps"`
}

// Launch is one app potato can start.
type Launch struct {
	// App is its catalog ID, and Name its display name.
	App  string `json:"app"`
	Name string `json:"name"`
	// Executable is the program's usual file name, to look for.
	Executable string `json:"executable"`
	// Path is the executable the friend picked (`potato launch set`), ""
	// while none is. It is a path on this machine: keep it out of logs.
	Path string `json:"path"`
}

// LauncherCleanup is `potato launcher remove -json`: what it found of
// potato's servers in the SPT launcher's settings. It names no files.
type LauncherCleanup struct {
	Schema int `json:"schema"`
	// Found says the settings were found; when false, nothing else is
	// set.
	Found bool `json:"found"`
	// Servers counts potato's servers there: removed, or with DryRun,
	// the ones that would be.
	Servers int  `json:"servers"`
	DryRun  bool `json:"dryRun"`
}
