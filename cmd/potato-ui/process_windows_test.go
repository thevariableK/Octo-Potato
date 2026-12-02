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
	t.Setenv("POTATO_UI_HELPER", "1")
	var log lineLog
	p, err := startCLI(context.Background(), os.Args[0], []string{"-test.run=^TestHelperProcess$"}, true, log.add)
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	if err := p.Send("hang"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	waitFor(t, "hanging", func() bool { return log.has("hanging") })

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
		// error says nothing. Left alone the helper would sleep for a
		// minute and then print this line.
		if log.has("got hang") {
			t.Fatal("child ran to completion instead of being ended")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child outlived the job handle")
	}
}
