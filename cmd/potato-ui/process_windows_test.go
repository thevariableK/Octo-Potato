//go:build windows

package main

import (
	"context"
	"os"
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
