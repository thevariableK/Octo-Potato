//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Closing the job's last handle is what Windows does when the companion
// dies; the child must end with it.
func TestChildEndsWithCompanion(t *testing.T) {
	var log lineLog
	p, err := startCLI(context.Background(), os.Args[0], helperArgs(t, "hang"), log.output())
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	waitFor(t, "ready", func() bool { return log.has("ready") })

	jobMu.Lock()
	job := jobHandle
	jobHandle = 0 // later tests get a fresh job
	jobMu.Unlock()
	if job == 0 {
		t.Fatal("no job object was created")
	}
	if err := windows.CloseHandle(job); err != nil {
		t.Fatalf("CloseHandle: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case <-done:
		// Windows reports exit code 0 for a process its job ended, so the
		// error says nothing. Left alone the helper would wait for stdin
		// to close and then end its stream.
		if log.hasEvent("stopped") {
			t.Fatal("child ran to completion instead of being ended")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child outlived the job handle")
	}
}

// A fast-exiting child (for example an immediate refusal) that exits before
// AssignProcessToJobObject runs must not fail tieToCompanion with AccessDenied.
func TestFastExitingChildNotMaskedByJobAssign(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cmd.Wait()

	// Wait until the child has actually exited (while cmd still holds its
	// process handle so its PID remains valid) to deterministically hit the
	// post-exit race window in tieToCompanion.
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess: %v", err)
	}
	defer windows.CloseHandle(proc)
	if _, err := windows.WaitForSingleObject(proc, 10_000); err != nil {
		t.Fatalf("WaitForSingleObject: %v", err)
	}

	if err := tieToCompanion(cmd); err != nil {
		t.Fatalf("tieToCompanion on exited child failed: %v", err)
	}
}
