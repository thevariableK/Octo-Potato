package main

import (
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

// compatCheck remembers that the CLI at a path passed the check, and what
// it said, until the file changes.
type compatCheck struct {
	// run holds one check at a time; waiting for it gives up with ctx.
	run  chan struct{}
	mu   sync.Mutex
	path string
	size int64
	mod  time.Time
	info compat.Info
}

// passed is what the CLI that last passed said about itself.
func (c *compatCheck) passed() compat.Info {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info
}

// ensure runs `potato version -json` and checks the answer, unless the same
// unchanged executable already passed. prefix goes before the arguments
// (tests run a helper through it).
func (c *compatCheck) ensure(ctx context.Context, path string, prefix []string) error {
	c.mu.Lock()
	if c.run == nil {
		c.run = make(chan struct{}, 1)
	}
	run := c.run
	c.mu.Unlock()
	select {
	case run <- struct{}{}:
		defer func() { <-run }()
	case <-ctx.Done():
		return ctx.Err()
	}
	st, statErr := os.Stat(path)
	c.mu.Lock()
	same := statErr == nil && c.path == path && c.size == st.Size() && c.mod.Equal(st.ModTime())
	if !same {
		c.path = ""
	}
	c.mu.Unlock()
	if same {
		return nil
	}
	name := filepath.Base(path)
	qctx, cancel := context.WithTimeout(ctx, capsTimeout)
	defer cancel()
	cmd := cliCommand(qctx, path, append(append([]string(nil), prefix...), "version", "-json")...)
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
	case errors.As(runErr, &exitErr) && exitErr.ExitCode() == 2 && out.buf.Len() == 0:
		// One from before `potato version` prints usage and exits 2.
	case errors.As(runErr, &exitErr):
		return fmt.Errorf("couldn't check %s: it failed (%v)", name, runErr)
	default:
		return fmt.Errorf("couldn't check %s: %v", name, innermost(runErr))
	}
	info, err := compat.Parse(out.buf.Bytes())
	if err == nil {
		err = compat.Check(info, eventsWanted)
	}
	if err != nil {
		return describeMismatch(path, info, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if statErr == nil {
		c.path, c.size, c.mod = path, st.Size(), st.ModTime()
	}
	c.info = info
	return nil
}

// innermost drops the path that exec and file errors carry: the message
// lands in the visible log.
func innermost(err error) error {
	var ee *exec.Error
	if errors.As(err, &ee) {
		return ee.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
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
