package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// HostProcess is a running potato host process.
type HostProcess interface {
	Wait() error
	Send(command string) error
}

// Process is a running potato process without interactive input.
type Process interface {
	Wait() error
}

// Runner starts the existing potato CLI. The CLI owns approvals, launcher
// setup, reconnect supervision, key recovery, and tunnel hardening; the UI
// supervises the process and renders its output.
type Runner interface {
	StartHost(ctx context.Context, onLine func(string)) (HostProcess, error)
	StartJoin(ctx context.Context, inviteText string, onLine func(string)) (Process, error)
}

// CLIProcessRunner runs a potato executable beside the UI or on PATH.
// Before each start it checks the executable works with this window.
type CLIProcessRunner struct {
	Path string
	// prefix goes before every argument list (tests run a helper).
	prefix []string
	compat compatCheck
}

func (r *CLIProcessRunner) start(ctx context.Context, args []string, interactive bool, onLine func(string)) (*cliProcess, error) {
	if err := r.compat.ensure(ctx, r.Path, r.prefix); err != nil {
		return nil, err
	}
	return startCLI(ctx, r.Path, append(append([]string(nil), r.prefix...), args...), interactive, onLine)
}

// maxLineBytes bounds one output line. A longer line is delivered in pieces
// instead of being buffered without limit.
const maxLineBytes = 64 * 1024

// lineWriter splits what a child process writes into lines. The exec package
// copies each of the child's output streams through it, and Wait returns only
// after that copying has finished, so no trailing output is lost.
type lineWriter struct {
	mu     sync.Mutex
	buf    []byte
	onLine func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 || i > maxLineBytes {
			if len(w.buf) < maxLineBytes {
				break
			}
			w.onLine(string(w.buf[:maxLineBytes]))
			w.buf = w.buf[maxLineBytes:]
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

type cliProcess struct {
	stdin  io.WriteCloser
	waitCh chan error
}

func (p *cliProcess) Wait() error {
	return <-p.waitCh
}

func (p *cliProcess) Send(command string) error {
	if p.stdin == nil {
		return fmt.Errorf("process input is unavailable")
	}
	_, err := fmt.Fprintln(p.stdin, command)
	return err
}

func startCLI(ctx context.Context, path string, args []string, interactive bool, onLine func(string)) (*cliProcess, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	hideConsole(cmd)
	// After the process is killed, don't wait forever on output pipes that
	// something it started may still hold open.
	cmd.WaitDelay = 2 * time.Second
	stdout := &lineWriter{onLine: onLine}
	stderr := &lineWriter{onLine: onLine}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	var stdin io.WriteCloser
	if interactive {
		var err error
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if err := tieToCompanion(cmd); err != nil {
		// Without the tie the process could outlive the window. Don't run
		// it that way: end it and report why.
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("couldn't tie potato to this window: %w", err)
	}
	p := &cliProcess{stdin: stdin, waitCh: make(chan error, 1)}
	go func() {
		err := cmd.Wait()
		stdout.flush()
		stderr.flush()
		p.waitCh <- err
	}()
	return p, nil
}

// StartHost starts `potato host`. Clipboard copying is left to the UI so the
// invite is copied only when the user presses Copy Invite.
func (r *CLIProcessRunner) StartHost(ctx context.Context, onLine func(string)) (HostProcess, error) {
	return r.start(ctx, []string{"host", "-copy=false"}, true, onLine)
}

// StartJoin starts `potato join` with the already validated invite.
func (r *CLIProcessRunner) StartJoin(ctx context.Context, inviteText string, onLine func(string)) (Process, error) {
	return r.start(ctx, []string{"join", "--", inviteText}, false, onLine)
}
