package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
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
type CLIProcessRunner struct {
	Path string
}

type cliProcess struct {
	stdin  io.WriteCloser
	waitCh chan error
	once   sync.Once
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
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	var stdin io.WriteCloser
	if interactive {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &cliProcess{stdin: stdin, waitCh: make(chan error, 1)}
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 4096), 1024*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
	}
	go scan(stdout)
	go scan(stderr)
	go func() {
		err := cmd.Wait()
		if stdin != nil {
			stdin.Close()
		}
		p.once.Do(func() { p.waitCh <- err })
	}()
	return p, nil
}

// StartHost starts `potato host`. Clipboard copying is left to the UI so the
// invite is copied only when the user presses Copy Invite.
func (r CLIProcessRunner) StartHost(ctx context.Context, onLine func(string)) (HostProcess, error) {
	return startCLI(ctx, r.Path, []string{"host", "-copy=false"}, true, onLine)
}

// StartJoin starts `potato join` with the already validated invite.
func (r CLIProcessRunner) StartJoin(ctx context.Context, inviteText string, onLine func(string)) (Process, error) {
	return startCLI(ctx, r.Path, []string{"join", "--", inviteText}, false, onLine)
}
