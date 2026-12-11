package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/compat"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// HostProcess is a running potato host process.
type HostProcess interface {
	Wait() error
	// Send writes a command to potato's stdin. Its answer is an ack
	// event with the same ID.
	Send(cmd stream.Command) error
}

// Process is a running potato join process.
type Process interface {
	Wait() error
	// Send writes a command to potato's stdin, as for HostProcess.
	Send(cmd stream.Command) error
}

// Output receives a potato process's output: Line gets each stderr line,
// for the visible log, and Event each event of its stream (stdout,
// decoded; see internal/stream). Stdout holds the invite, so it never
// reaches Line.
type Output struct {
	Line  func(string)
	Event func(any)
}

// HostOptions says which host to start.
type HostOptions struct {
	// Share is a saved share's name; "" starts the default identity.
	Share string
	// CreateOnly asks the CLI to refuse an existing share under its lock.
	CreateOnly bool
	// App, if set, is what a new share serves (-app): a catalog app, or
	// apps.Custom for the ports in TCP and UDP.
	App string
	// TCP and UDP are a custom share's ports, comma-separated (-tcp, -udp;
	// both are passed, so a protocol left empty shares nothing), and
	// Target, if set, the address its server listens on (-target).
	TCP, UDP, Target string
	// KeepGuests, if set, is the digest of the audience change this start
	// confirms (-keep-guests=<digest>).
	KeepGuests string
	// SelfTest starts an ephemeral connection-test share (-selftest) without
	// saving a share or touching saved access state.
	SelfTest bool
}

// service is the part of o that says what a new share serves: what Start
// hosting passes again until potato records the share.
func (o HostOptions) service() HostOptions {
	return HostOptions{App: o.App, TCP: o.TCP, UDP: o.UDP, Target: o.Target}
}

// Runner starts the existing potato CLI. The CLI owns approvals, launcher
// setup, reconnect supervision, key recovery, and tunnel hardening; the UI
// supervises the process and renders its events. Ending ctx stops the
// process: its stdin closes, which potato takes as a request to stop, and
// it is killed if it hasn't ended within stopGrace.
type Runner interface {
	StartHost(ctx context.Context, opts HostOptions, out Output) (HostProcess, error)
	StartJoin(ctx context.Context, inviteText string, out Output) (Process, error)
}

// CLIProcessRunner runs a potato executable beside the UI or on PATH.
// Before each start it checks the executable works with this window.
type CLIProcessRunner struct {
	Path string
	// prefix goes before every argument list (tests run a helper).
	prefix []string
	compat compatCheck
}

// CLIInfo checks the potato executable as a run would, and says what it
// is.
func (r *CLIProcessRunner) CLIInfo(ctx context.Context) (compat.Info, error) {
	if err := r.compat.ensure(ctx, r.Path, r.prefix); err != nil {
		return compat.Info{}, err
	}
	return r.compat.passed(), nil
}

func (r *CLIProcessRunner) start(ctx context.Context, args []string, out Output) (*cliProcess, error) {
	return r.startNeeding(ctx, args, out, "", "")
}

// startNeeding is start, refusing a CLI without feature (none if "") and
// saying it can't do what.
func (r *CLIProcessRunner) startNeeding(ctx context.Context, args []string, out Output, feature, what string) (*cliProcess, error) {
	if err := r.compat.ensure(ctx, r.Path, r.prefix); err != nil {
		return nil, err
	}
	if info := r.compat.passed(); feature != "" {
		if err := compat.Require(info, feature, what); err != nil {
			return nil, describeMismatch(r.Path, info, err)
		}
	}
	return startCLI(ctx, r.Path, append(append([]string(nil), r.prefix...), args...), out)
}

// maxLineBytes bounds one stderr line. A longer line is delivered in
// pieces instead of being buffered without limit.
const maxLineBytes = 64 * 1024

// maxEventBytes bounds one event. Events aren't split: a longer one is
// broken, and ends the run.
const maxEventBytes = 1 << 20

// stopGrace is how long a stopped potato gets to close its tunnel and end
// before it is killed. A variable for tests.
var stopGrace = 3 * time.Second

// lineWriter splits what a child process writes into lines. The exec package
// copies each of the child's output streams through it, and Wait returns only
// after that copying has finished, so no trailing output is lost.
type lineWriter struct {
	mu     sync.Mutex
	buf    []byte
	max    int // 0: maxLineBytes
	onLine func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	max := w.max
	if max == 0 {
		max = maxLineBytes
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 || i > max {
			if len(w.buf) < max {
				break
			}
			w.onLine(string(w.buf[:max]))
			w.buf = w.buf[max:]
			continue
		}
		w.onLine(strings.TrimRight(string(w.buf[:i]), "\r"))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

// flush delivers a final line that had no newline.
func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.onLine(strings.TrimRight(string(w.buf), "\r"))
		w.buf = nil
	}
}

// brokenStream is why a run's event stream couldn't be used. It explains
// the run's end better than anything potato logged afterwards.
type brokenStream struct{ err error }

func (b *brokenStream) Error() string { return b.err.Error() }
func (b *brokenStream) Unwrap() error { return b.err }

type cliProcess struct {
	stdin  io.WriteCloser
	sendMu sync.Mutex // one command written at a time
	waitCh chan error

	// name is the executable's file name, for messages.
	name string
	// stop ends the process early, when its stream can't be used.
	stop context.CancelFunc

	mu     sync.Mutex
	hello  bool  // the stream's hello arrived and passed
	failed error // why the stream couldn't be used; Wait returns it
}

func (p *cliProcess) Wait() error {
	return <-p.waitCh
}

func (p *cliProcess) Send(cmd stream.Command) error {
	b, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		p.sendMu.Lock()
		defer p.sendMu.Unlock()
		_, err := p.stdin.Write(append(b, '\n'))
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(sendTimeout):
		// A potato that stops reading would hold the window's call, and
		// every one after it, for good: stop it instead.
		p.fail(errors.New("potato stopped reading its commands"))
		return errors.New("potato didn't take the command, so it was stopped")
	}
}

// sendTimeout is how long Send waits for potato to take a command.
var sendTimeout = 5 * time.Second

// fail records why the run can't go on, once, and stops the process.
func (p *cliProcess) fail(err error) {
	p.mu.Lock()
	if p.failed == nil {
		p.failed = &brokenStream{err}
	}
	p.mu.Unlock()
	p.stop()
}

// event handles one stdout line. The first event must be a hello that
// passes the same check as `potato version -json`; any line that isn't an
// event ends the run, since the window can't follow what potato does.
// Messages never quote the line: it may hold the invite.
func (p *cliProcess) event(line string, deliver func(any)) {
	p.mu.Lock()
	failed, hello := p.failed != nil, p.hello
	p.mu.Unlock()
	if failed {
		return
	}
	ev, err := stream.Decode([]byte(line))
	if err != nil {
		p.fail(fmt.Errorf("%s wrote output this window can't read (%v)", p.name, err))
		return
	}
	if ev == nil {
		return // an event from a newer potato
	}
	if !hello {
		h, ok := ev.(*stream.Hello)
		if !ok {
			p.fail(fmt.Errorf("%s didn't start its event stream with hello", p.name))
			return
		}
		info := compat.Info{Schema: compat.Schema, Build: h.Build, Catalog: h.Catalog, Events: h.Schema}
		if err := compat.Check(info, eventsWanted); err != nil {
			p.fail(describeMismatch(p.name, info, err))
			return
		}
		p.mu.Lock()
		p.hello = true
		p.mu.Unlock()
	}
	deliver(ev)
}

// cliCommand runs potato at path without a console window, in potato's own
// folder: potato looks for the SPT launcher's settings in its working
// folder too, and the companion's, wherever a link click started it, is
// no place to look. It runs only a program found by its full path, and on
// Windows only an .exe: a .cmd or .bat would run through cmd.exe, which
// reads the arguments as commands.
func cliCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	hideConsole(cmd)
	switch {
	case !filepath.IsAbs(path):
		cmd.Err = fmt.Errorf("%s wasn't found beside this window or on PATH", path)
	case runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(cmd.Path), ".exe"):
		cmd.Err = fmt.Errorf("%s isn't a program potato runs", filepath.Base(cmd.Path))
	default:
		cmd.Dir = filepath.Dir(path)
	}
	return cmd
}

func startCLI(ctx context.Context, path string, args []string, out Output) (*cliProcess, error) {
	ctx, stop := context.WithCancel(ctx)
	cmd := cliCommand(ctx, path, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	// Stopping closes stdin, which potato takes as a request to stop: it
	// closes its tunnel, releases its share and ends its stream. If it is
	// still running stopGrace later, it is killed; so are output pipes
	// something it started may still hold open.
	cmd.Cancel = stdin.Close
	cmd.WaitDelay = stopGrace
	p := &cliProcess{stdin: stdin, waitCh: make(chan error, 1), name: filepath.Base(path), stop: stop}
	events := &lineWriter{max: maxEventBytes, onLine: func(line string) { p.event(line, out.Event) }}
	logs := &lineWriter{onLine: out.Line}
	cmd.Stdout = events
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		stop()
		return nil, fmt.Errorf("%s: %v", filepath.Base(path), innermost(err))
	}
	if err := tieToCompanion(cmd); err != nil {
		// Without the tie the process could outlive the window. Don't run
		// it that way: end it and report why.
		cmd.Process.Kill()
		cmd.Wait()
		stop()
		return nil, fmt.Errorf("couldn't tie potato to this window: %w", err)
	}
	go func() {
		err := cmd.Wait()
		events.flush()
		logs.flush()
		stop()
		p.mu.Lock()
		if p.failed != nil {
			err = p.failed
		}
		p.mu.Unlock()
		p.waitCh <- err
	}()
	return p, nil
}

// StartHost starts `potato host -events json`. Clipboard copying is left
// to the UI so the invite is copied only when the user presses Copy Invite.
func (r *CLIProcessRunner) StartHost(ctx context.Context, opts HostOptions, out Output) (HostProcess, error) {
	if opts.SelfTest {
		return r.startNeeding(ctx, hostArgs(opts), out, compat.SelfTest, "run a connection test")
	}
	if opts.CreateOnly {
		// A CLI from before -create-only would stop at the flag, with
		// only its usage to show for it.
		return r.startNeeding(ctx, hostArgs(opts), out, compat.CreateOnly, "create a new share without risking an existing one")
	}
	return r.start(ctx, hostArgs(opts), out)
}

func hostArgs(opts HostOptions) []string {
	args := []string{"host", "-events", "json", "-copy=false"}
	if opts.SelfTest {
		return append(args, "-selftest")
	}
	if opts.Share != "" {
		args = append(args, "-share", opts.Share)
	}
	if opts.CreateOnly {
		args = append(args, "-create-only")
	}
	if opts.App != "" {
		args = append(args, "-app", opts.App)
	}
	if opts.App == apps.Custom {
		args = append(args, "-tcp="+opts.TCP, "-udp="+opts.UDP)
	}
	if opts.Target != "" {
		args = append(args, "-target="+opts.Target)
	}
	if opts.KeepGuests != "" {
		args = append(args, "-keep-guests="+opts.KeepGuests)
	}
	return args
}

// StartJoin starts `potato join -events json` with the already validated
// invite.
func (r *CLIProcessRunner) StartJoin(ctx context.Context, inviteText string, out Output) (Process, error) {
	return r.start(ctx, []string{"join", "-events", "json", "--", inviteText}, out)
}
