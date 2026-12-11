package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// LaunchStore reads and sets the program potato starts for an app
// (`potato launch`). The CLI owns that setting. Paths are the friend's
// own: errors may quote them, so they go to the Join screen, never the
// log.
type LaunchStore interface {
	Launches(ctx context.Context) (lists.Launches, error)
	SetLaunch(ctx context.Context, app, path string) error
}

// ProgramPicker asks the user for a program: title says what for, and
// name is its usual file name. It returns "" when they cancel.
type ProgramPicker interface {
	PickProgram(title, name string) (string, error)
}

// Launches runs `potato launch list -json`.
func (r *CLIProcessRunner) Launches(ctx context.Context) (lists.Launches, error) {
	out, err := r.capture(ctx, "list the programs potato starts", listTimeout, "launch", "list", "-json")
	if err != nil {
		return lists.Launches{}, err
	}
	name := filepath.Base(r.Path)
	var l lists.Launches
	if err := json.Unmarshal(out, &l); err != nil {
		return lists.Launches{}, fmt.Errorf("couldn't read %s's list of programs (%d bytes)", name, len(out))
	}
	if l.Schema != lists.Schema {
		return lists.Launches{}, fmt.Errorf("%s lists programs in format %d, and this window reads %d: install both from the same release", name, l.Schema, lists.Schema)
	}
	return l, nil
}

// SetLaunch runs `potato launch set <app> <path>`.
func (r *CLIProcessRunner) SetLaunch(ctx context.Context, app, path string) error {
	if !apps.ValidID(app) || !filepath.IsAbs(path) {
		return errors.New("pick the program's file")
	}
	_, err := r.capture(ctx, "set the program", changeTimeout, "launch", "set", app, path)
	return err
}

// launchTarget is the app join run run can start: it must be the
// current join, forwarding, for an invite whose app potato can start.
func (s *PotatoService) launchTarget(run int64) (apps.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.joinPlan.Profile
	switch {
	case s.deps.Launches == nil || s.deps.Picker == nil:
		return apps.Profile{}, errors.New("this window can't start games")
	case run == 0 || run != s.joinID:
		return apps.Profile{}, errors.New("that join has ended")
	case s.state.Join.Phase != PhaseReady:
		return apps.Profile{}, errors.New("wait until the join forwards its ports")
	case p == nil || p.Action.Launch == nil || s.joinPlan.Primary == 0:
		return apps.Profile{}, errors.New("this invite isn't for a game potato can start")
	}
	return *p, nil
}

// beginLaunch marks a launch or program choice for join run run as under
// way; end clears it. One runs at a time: each may wait on a file dialog.
// A new join clears both, so one that outlives its join doesn't mark the
// next.
func (s *PotatoService) beginLaunch(run int64) (end func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.LaunchBusy {
		return nil, errors.New("the game is being started already")
	}
	s.launchRun, s.state.LaunchBusy, s.state.LaunchError = run, true, ""
	return func() {
		s.mu.Lock()
		if s.launchRun != run {
			s.mu.Unlock()
			return
		}
		s.launchRun, s.state.LaunchBusy = 0, false
		state := s.snapshotLocked()
		s.mu.Unlock()
		s.emit(state)
	}, nil
}

// launchFailed shows why on the Join screen, since it may name files, and
// returns an error for the button that doesn't. Join run run's error
// shows only while it is the current join.
func (s *PotatoService) launchFailed(run int64, err error) error {
	s.mu.Lock()
	if s.joinID != run {
		s.mu.Unlock()
		return errors.New("that join has ended")
	}
	s.state.LaunchError = err.Error()
	state := s.snapshotLocked()
	s.mu.Unlock()
	s.emit(state)
	return errors.New("couldn't start the game; the Join screen says why")
}

// LaunchGame starts the invite's game for join run run, connected to the
// forwarded address: potato starts it and follows it, and its exit ends
// the join. The first time, it asks which program to run.
func (s *PotatoService) LaunchGame(run int64) error {
	app, err := s.launchTarget(run)
	if err != nil {
		return err
	}
	end, err := s.beginLaunch(run)
	if err != nil {
		return err
	}
	defer end()
	s.emit(s.State())
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	l, err := s.deps.Launches.Launches(ctx)
	cancel()
	if err != nil {
		return s.launchFailed(run, err)
	}
	set := false
	known := false
	for _, a := range l.Apps {
		if a.App == app.ID {
			known, set = true, a.Path != ""
		}
	}
	if !known {
		return s.launchFailed(run, fmt.Errorf("this potato.exe can't start %s: install it and this window from the same release", app.Name))
	}
	if !set {
		picked, err := s.pickProgram(app)
		if err != nil {
			return s.launchFailed(run, err)
		}
		if !picked {
			return nil
		}
	}
	if err := s.sendJoinCommand(run, "launch"); err != nil {
		return s.launchFailed(run, err)
	}
	return nil
}

// ChooseProgram asks which program starts the game of join run run, for
// this launch and later ones.
func (s *PotatoService) ChooseProgram(run int64) error {
	app, err := s.launchTarget(run)
	if err != nil {
		return err
	}
	end, err := s.beginLaunch(run)
	if err != nil {
		return err
	}
	defer end()
	s.emit(s.State())
	if _, err := s.pickProgram(app); err != nil {
		return s.launchFailed(run, err)
	}
	return nil
}

// pickProgram asks for app's program and has potato keep it. picked is
// false when the user cancelled. The dialog takes as long as the user
// does; potato's time starts once they've chosen.
func (s *PotatoService) pickProgram(app apps.Profile) (picked bool, err error) {
	exe := app.Action.Launch.Executable
	path, err := s.deps.Picker.PickProgram(fmt.Sprintf("Choose %s's program (%s)", app.Name, exe), exe)
	if err != nil || path == "" {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), changeTimeout)
	defer cancel()
	if err := s.deps.Launches.SetLaunch(ctx, app.ID, path); err != nil {
		return false, err
	}
	return true, nil
}

// dialogCancelled is how the Wails file dialog says the user cancelled.
const dialogCancelled = "cancelled by user"

// pickResult turns a file dialog's answer into a ProgramPicker's: a
// cancelled dialog picked nothing, and that isn't an error.
func pickResult(path string, err error) (string, error) {
	if path == "" && err != nil && err.Error() == dialogCancelled {
		return "", nil
	}
	return path, err
}

// sendJoinCommand runs one command in join run run and returns what
// potato answered: nil if it worked, else why not, in potato's words,
// which name no files. As for the host, the write and the wait happen
// outside the lock, and a command for a run that isn't current isn't
// sent.
func (s *PotatoService) sendJoinCommand(run int64, command string) error {
	s.mu.Lock()
	proc, done, acks := s.joinProc, s.joinDone, s.joinAcks
	if proc == nil || run != s.joinID {
		s.mu.Unlock()
		return errors.New("that join has ended")
	}
	s.joinCommands++
	id := strconv.FormatInt(s.joinCommands, 10)
	answer := make(chan *stream.Ack, 1)
	acks[id] = answer
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(acks, id)
		s.mu.Unlock()
	}()

	if err := proc.Send(stream.Command{ID: id, Line: command}); err != nil {
		return err
	}
	var ack *stream.Ack
	select {
	case ack = <-answer:
	case <-done:
		select {
		case ack = <-answer:
		default:
			return errors.New("potato stopped before running the command")
		}
	case <-time.After(commandWait):
		return fmt.Errorf("potato didn't answer within %v", commandWait)
	}
	if ack.Error != nil {
		if ack.Error.Code == "unknown-command" {
			// A join runs on an older potato.exe, which then doesn't
			// know every command this window has.
			return errors.New("potato.exe is too old for this. Install it and this window from the same release")
		}
		return errors.New(ack.Error.Message)
	}
	if line := strings.TrimSpace(ack.Message); line != "" {
		s.emitLog("join", run, line)
	}
	return nil
}
