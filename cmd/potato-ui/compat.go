package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/compat"
)

// version is set at build time (-ldflags "-X main.version=..."), like the
// CLI's. Local builds leave it empty.
var version string

// eventsWanted is the CLI event schema the companion reads: 0, the log
// lines, until it consumes `-events json`.
const eventsWanted = 0

// capsTimeout bounds `potato version -json`, which does no work.
const capsTimeout = 10 * time.Second

// compatCheck remembers that the CLI at a path passed the check, until the
// file changes.
type compatCheck struct {
	mu   sync.Mutex
	path string
	size int64
	mod  time.Time
}

// ensure runs `potato version -json` and checks the answer, unless the same
// unchanged executable already passed. prefix goes before the arguments
// (tests run a helper through it).
func (c *compatCheck) ensure(ctx context.Context, path string, prefix []string) error {
	st, statErr := os.Stat(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if statErr == nil && c.path == path && c.size == st.Size() && c.mod.Equal(st.ModTime()) {
		return nil
	}
	c.path = ""
	ctx, cancel := context.WithTimeout(ctx, capsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, append(append([]string(nil), prefix...), "version", "-json")...)
	hideConsole(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		// A CLI from before the query rejects nothing (it prints its
		// version as text); failing to run at all is reported as such.
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return fmt.Errorf("couldn't check %s: %w", path, err)
		}
	}
	info, err := compat.Parse(out.Bytes())
	if err == nil {
		err = compat.Check(info, eventsWanted)
	}
	if err != nil {
		return describeMismatch(path, info, err)
	}
	if statErr == nil {
		c.path, c.size, c.mod = path, st.Size(), st.ModTime()
	}
	return nil
}

// describeMismatch says which program to update. It names the executable
// without its folder: the message lands in the visible log.
func describeMismatch(path string, cli compat.Info, err error) error {
	ui := compat.BuildVersion(version)
	cliBuild := cli.Build
	if cliBuild == "" {
		cliBuild = "an older build"
	}
	var m *compat.Mismatch
	what := "Install both from the same release"
	if errors.As(err, &m) {
		switch {
		case m.Older:
			what = "Update potato.exe to this window's release"
		case m.Newer:
			what = "Update this window (potato-ui) to potato.exe's release"
		}
	}
	return fmt.Errorf("%s (%s) doesn't match this window (%s): %v. %s", filepath.Base(path), cliBuild, ui, err, what)
}
