package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLineWriter(t *testing.T) {
	var got []string
	w := &lineWriter{onLine: func(s string) { got = append(got, s) }}
	for _, chunk := range []string{"one\r\ntw", "o\n\nthr", "ee"} {
		if n, err := w.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if want := []string{"one", "two", ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	w.flush()
	w.flush()
	if want := []string{"one", "two", "", "three"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lines after flush = %q, want %q", got, want)
	}
}

func TestLineWriterBoundsLongLines(t *testing.T) {
	var got []string
	w := &lineWriter{onLine: func(s string) { got = append(got, s) }}
	long := strings.Repeat("x", maxLineBytes+10)
	w.Write([]byte(long + "\nafter\n"))
	if len(got) != 3 || got[0]+got[1] != long || len(got[0]) != maxLineBytes || got[2] != "after" {
		t.Fatalf("got %d lines with lengths %d, %d", len(got), len(got[0]), len(got[1]))
	}
}

// TestHelperProcess is the child that TestStartCLI runs: it stands in for
// the potato CLI.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("POTATO_UI_HELPER") != "1" {
		t.Skip("only runs as a child of TestStartCLI")
	}
	fmt.Println("ready")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "hang" {
		fmt.Println("hanging")
		time.Sleep(time.Minute)
	}
	fmt.Fprintln(os.Stderr, "got "+line)
	fmt.Print("tail")
	os.Exit(3)
}

type lineLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineLog) add(s string) {
	l.mu.Lock()
	l.lines = append(l.lines, s)
	l.mu.Unlock()
}

func (l *lineLog) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if line == s {
			return true
		}
	}
	return false
}

func TestStartCLI(t *testing.T) {
	t.Setenv("POTATO_UI_HELPER", "1")
	args := []string{"-test.run=^TestHelperProcess$"}

	// Output from both streams arrives, commands reach stdin, and the last
	// line is delivered before Wait returns even without a newline.
	var log lineLog
	p, err := startCLI(context.Background(), os.Args[0], args, true, log.add)
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	waitFor(t, "first line", func() bool { return log.has("ready") })
	if err := p.Send("hello"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := p.Wait(); err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("Wait = %v, want exit status 3", err)
	}
	if !log.has("got hello") || !log.has("tail") {
		t.Fatalf("lines = %q", log.lines)
	}

	// Cancelling the context ends a process that would otherwise stay.
	var log2 lineLog
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err = startCLI(ctx, os.Args[0], args, true, log2.add)
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	if err := p.Send("hang"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	waitFor(t, "hanging", func() bool { return log2.has("hanging") })
	cancel()
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Wait after cancel returned no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("process survived cancellation")
	}
}
