package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/compat"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// version is set at build time (-ldflags "-X main.version=..."), like the
// CLI's. Local builds leave it empty.
var version string

// eventsWanted is the CLI event schema the companion reads (`-events
// json`, internal/stream). A CLI with a newer one still writes everything
// this schema has.
const eventsWanted = stream.Schema

// capsTimeout bounds `potato version -json`, which does no work (a first
// run may still wait on an antivirus scan). A variable for tests.
var capsTimeout = 10 * time.Second

// maxCapsOutput bounds what the query's output is read into.
const maxCapsOutput = 64 * 1024

// cappedBuffer keeps the first maxCapsOutput bytes written to it.
type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := maxCapsOutput - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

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
	name := filepath.Base(path)
	qctx, cancel := context.WithTimeout(ctx, capsTimeout)
	defer cancel()
	cmd := exec.CommandContext(qctx, path, append(append([]string(nil), prefix...), "version", "-json")...)
	hideConsole(cmd)
	var out cappedBuffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case qctx.Err() != nil:
		return fmt.Errorf("couldn't check %s: it didn't answer within %v; try again", name, capsTimeout)
	case runErr == nil:
		// A CLI from before the query prints its version as text, which
		// Parse reports as too old.
	case errors.As(runErr, &exitErr) && exitErr.ExitCode() == 2 && out.Len() == 0:
		// One from before `potato version` prints usage and exits 2.
	case errors.As(runErr, &exitErr):
		return fmt.Errorf("couldn't check %s: it failed (%v)", name, runErr)
	default:
		return fmt.Errorf("couldn't check %s: %v", name, innermost(runErr))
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

// innermost drops the path that exec and file errors carry: the message
// lands in the visible log.
func innermost(err error) error {
	var ee *exec.Error
	if errors.As(err, &ee) {
		return ee.Err
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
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
			what = fmt.Sprintf("Update %s to this window's release", filepath.Base(path))
		case m.Newer:
			what = fmt.Sprintf("Update this window (potato-ui) to %s's release", filepath.Base(path))
		}
	}
	return fmt.Errorf("%s (%s) doesn't match this window (%s): %v. %s", filepath.Base(path), cliBuild, ui, err, what)
}
