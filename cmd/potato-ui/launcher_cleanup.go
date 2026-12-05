package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/thevariableK/Octo-Potato/internal/lists"
)

// A join for Fika adds the host's server to the SPT launcher found beside
// potato.exe, and leaves it there for the next time. The Join screen
// offers to take potato's servers back out, only while there are some:
// most people never use SPT, and see nothing of this.

// LauncherCleaner finds or removes potato's servers in the SPT launcher
// (`potato launcher remove -json`). Errors may quote potato's message,
// which can name files: they go to the Join screen, never the log.
type LauncherCleaner interface {
	LauncherServers(ctx context.Context, remove bool) (lists.LauncherCleanup, error)
}

// codeLauncherOpen is potato's refusal to edit the launcher's settings
// while it runs.
const codeLauncherOpen = "launcher-open"

// LauncherServers runs `potato launcher remove -json`, with -dry-run
// unless remove.
func (r *CLIProcessRunner) LauncherServers(ctx context.Context, remove bool) (lists.LauncherCleanup, error) {
	what, timeout := "look for potato's servers in the SPT launcher", listTimeout
	args := []string{"launcher", "remove", "-json"}
	if remove {
		what, timeout = "remove potato's servers from the SPT launcher", changeTimeout
	} else {
		args = append(args, "-dry-run")
	}
	out, err := r.capture(ctx, what, timeout, args...)
	if err != nil {
		return lists.LauncherCleanup{}, err
	}
	name := filepath.Base(r.Path)
	var c lists.LauncherCleanup
	if err := json.Unmarshal(out, &c); err != nil {
		return lists.LauncherCleanup{}, fmt.Errorf("couldn't read what %s found in the SPT launcher (%d bytes)", name, len(out))
	}
	if c.Schema != lists.Schema {
		return lists.LauncherCleanup{}, fmt.Errorf("%s reports in format %d, and this window reads %d: install both from the same release", name, c.Schema, lists.Schema)
	}
	return c, nil
}

// CheckLauncher counts potato's servers in the SPT launcher, for the Join
// screen's offer to remove them. It never fails: without a count, there's
// no offer.
func (s *PotatoService) CheckLauncher() error {
	if s.deps.Launcher == nil || s.closing.Load() {
		return nil
	}
	s.launcherMu.Lock()
	defer s.launcherMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*listTimeout)
	defer cancel()
	c, err := s.deps.Launcher.LauncherServers(ctx, false)
	if err != nil {
		c = lists.LauncherCleanup{}
	}
	s.update(func(state *UIState) {
		// A new count makes the last removal's report old news.
		if !state.LauncherBusy && state.LauncherServers != c.Servers {
			state.LauncherMessage, state.LauncherError = "", ""
		}
		state.LauncherServers = c.Servers
	})
	return nil
}

// checkLauncherLater counts again in the background, after a join ended:
// it may have added a server.
func (s *PotatoService) checkLauncherLater() {
	if s.deps.Launcher != nil && !s.closing.Load() {
		go s.CheckLauncher()
	}
}

// RemoveLauncherServers takes potato's servers out of the SPT launcher.
// Why it failed, which may name files, goes to the Join screen; the error
// returned only says where to look.
func (s *PotatoService) RemoveLauncherServers() error {
	if s.deps.Launcher == nil {
		return errors.New("this window can't change the SPT launcher")
	}
	s.mu.Lock()
	switch {
	case s.joinCancel != nil:
		s.mu.Unlock()
		return errors.New("stop joining first: the join uses its server in the launcher")
	case s.state.LauncherBusy:
		s.mu.Unlock()
		return errors.New("potato's servers are being removed already")
	}
	s.state.LauncherBusy = true
	s.state.LauncherMessage, s.state.LauncherError = "", ""
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)

	// The result is recorded before a count waiting behind it runs.
	s.launcherMu.Lock()
	defer s.launcherMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*changeTimeout)
	c, err := s.deps.Launcher.LauncherServers(ctx, true)
	cancel()
	if err != nil {
		var ce *cliError
		msg := err.Error()
		if errors.As(err, &ce) && ce.Code == codeLauncherOpen {
			msg = "Close the SPT launcher first: it would put the servers back when it closes."
		}
		s.update(func(state *UIState) { state.LauncherBusy, state.LauncherError = false, msg })
		return errors.New("couldn't remove potato's servers from the SPT launcher; the Join screen says why")
	}
	msg := fmt.Sprintf("Removed %s from your SPT launcher.", plural(c.Servers, "potato server", "potato servers"))
	switch {
	case !c.Found:
		msg = "potato no longer finds SPT beside potato.exe, so there's nothing to remove."
	case c.Servers == 0:
		msg = "Your SPT launcher has no potato servers."
	}
	s.update(func(state *UIState) {
		state.LauncherBusy, state.LauncherServers, state.LauncherMessage = false, 0, msg
	})
	s.emitLog("join", 0, msg)
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
