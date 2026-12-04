package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/stream"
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

// helperInvite is the invite the helper's hosting event carries.
const helperInvite = "potato://join/helper-secret"

// TestHelperProcess is the child that TestStartCLI runs: it stands in for
// `potato host -events json`. POTATO_UI_HELPER picks how it behaves:
// "events" says hello, reports hosting, logs and acknowledges commands and
// stops when stdin closes; "hang" ignores stdin closing; "bad-hello",
// "no-hello" and "garbage" break the stream in those ways.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("POTATO_UI_HELPER")
	if mode == "" {
		t.Skip("only runs as a child of TestStartCLI")
	}
	event := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	}
	hello := stream.Hello{Type: stream.TypeHello, Schema: stream.Schema, Build: "helper", Catalog: apps.Revision()}
	switch mode {
	case "bad-hello":
		hello.Catalog = "000000000000"
	case "no-hello":
		event(stream.Waiting{Type: stream.TypeWaiting, ID: "x"})
	case "garbage":
		fmt.Println("not an event " + helperInvite)
	}
	event(hello)
	event(stream.Hosting{Type: stream.TypeHosting, Invite: helperInvite, Ports: []stream.Endpoint{}})
	fmt.Fprintln(os.Stderr, "ready")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var cmd stream.Command
		json.Unmarshal(in.Bytes(), &cmd)
		fmt.Fprintln(os.Stderr, "got "+cmd.Line)
		event(stream.Ack{Type: stream.TypeAck, ID: cmd.ID, Message: "ok"})
	}
	if mode == "hang" {
		fmt.Fprintln(os.Stderr, "ignoring stdin")
		time.Sleep(time.Minute)
	}
	event(stream.Stopped{Type: stream.TypeStopped})
	os.Exit(0)
}

type lineLog struct {
	mu     sync.Mutex
	lines  []string
	events []any
}

func (l *lineLog) add(s string) {
	l.mu.Lock()
	l.lines = append(l.lines, s)
	l.mu.Unlock()
}

func (l *lineLog) event(ev any) {
	l.mu.Lock()
	l.events = append(l.events, ev)
	l.mu.Unlock()
}

func (l *lineLog) output() Output { return Output{Line: l.add, Event: l.event} }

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

func (l *lineLog) hasEvent(typ string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range l.events {
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), `"type":"`+typ+`"`) {
			return true
		}
	}
	return false
}

func helperArgs(t *testing.T, mode string) []string {
	t.Setenv("POTATO_UI_HELPER", mode)
	return []string{"-test.run=^TestHelperProcess$"}
}

func waitErr(t *testing.T, p *cliProcess, within time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(within):
		t.Fatalf("the process didn't end within %v", within)
		return nil
	}
}

func TestStartCLI(t *testing.T) {
	old := stopGrace
	t.Cleanup(func() { stopGrace = old })

	// Events arrive decoded and stderr as lines; commands reach stdin;
	// stopping closes stdin, and potato ends on its own, with its stopped
	// event, well before the grace period.
	stopGrace = 20 * time.Second
	var log lineLog
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := startCLI(ctx, os.Args[0], helperArgs(t, "events"), log.output())
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	// stdout and stderr are separate pipes: neither waits for the other.
	waitFor(t, "ready and the stream's start", func() bool {
		return log.has("ready") && log.hasEvent(stream.TypeHello) && log.hasEvent(stream.TypeHosting)
	})
	if err := p.Send(stream.Command{ID: "1", Line: "list"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	waitFor(t, "the command's answer", func() bool { return log.has("got list") && log.hasEvent(stream.TypeAck) })
	start := time.Now()
	cancel()
	waitErr(t, p, 10*time.Second)
	if time.Since(start) > 10*time.Second || !log.hasEvent(stream.TypeStopped) {
		t.Fatalf("no clean stop: events = %v", log.events)
	}
	for _, line := range log.lines {
		if strings.Contains(line, helperInvite) {
			t.Errorf("the invite reached the log: %q", line)
		}
	}

	// One that ignores the request is killed after the grace period.
	stopGrace = 300 * time.Millisecond
	var log2 lineLog
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	p, err = startCLI(ctx2, os.Args[0], helperArgs(t, "hang"), log2.output())
	if err != nil {
		t.Fatalf("startCLI: %v", err)
	}
	waitFor(t, "ready", func() bool { return log2.has("ready") })
	cancel2()
	if err := waitErr(t, p, 10*time.Second); err == nil {
		t.Fatal("a killed process reported success")
	}
}

// A stream the window can't follow ends the run with the reason, before
// anything from it is acted on.
func TestStartCLIBrokenStream(t *testing.T) {
	for mode, says := range map[string]string{
		"bad-hello": "doesn't match this window",
		"no-hello":  "didn't start its event stream with hello",
		"garbage":   "can't read",
	} {
		t.Run(mode, func(t *testing.T) {
			var log lineLog
			p, err := startCLI(context.Background(), os.Args[0], helperArgs(t, mode), log.output())
			if err != nil {
				t.Fatalf("startCLI: %v", err)
			}
			err = waitErr(t, p, 10*time.Second)
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Fatalf("Wait = %v, want %q", err, says)
			}
			if strings.Contains(err.Error(), helperInvite) {
				t.Errorf("the error quotes the stream: %v", err)
			}
			if log.hasEvent(stream.TypeHosting) {
				t.Error("an event after the broken start was delivered")
			}
		})
	}
}
