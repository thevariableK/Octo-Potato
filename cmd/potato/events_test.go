package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestEventsMode(t *testing.T) {
	if on, err := eventsMode(""); on || err != nil {
		t.Errorf(`"": %v, %v`, on, err)
	}
	if on, err := eventsMode("json"); !on || err != nil {
		t.Errorf("json: %v, %v", on, err)
	}
	if _, err := eventsMode("text"); err == nil {
		t.Error("text accepted")
	}
}

func TestEventsEmit(t *testing.T) {
	var nilEvents *events
	nilEvents.emit(newHello()) // no -events: nothing to write, no panic

	var b bytes.Buffer
	e := newEvents(&b)
	e.emit(newHello())
	e.emit(newStopped(nil))
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("%q", b.String())
	}
	var hello map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &hello); err != nil {
		t.Fatal(err)
	}
	if hello["type"] != "hello" || hello["schema"] != float64(eventSchema) || hello["catalog"] != apps.Revision() || hello["build"] != buildVersion() {
		t.Errorf("hello: %v", hello)
	}
	if lines[1] != `{"type":"stopped","error":null}` {
		t.Errorf("stopped: %s", lines[1])
	}

	// stopped ends the stream: a late event can't follow it.
	b.Reset()
	e = newEvents(&b)
	e.stop(errors.New("x"))
	e.emit(newHello())
	e.stop(nil)
	if strings.Count(b.String(), "\n") != 1 || !strings.Contains(b.String(), `"stopped"`) {
		t.Errorf("after stopped: %q", b.String())
	}

	// A reader that went away stops the stream, not the host.
	w := &failingWriter{}
	e = newEvents(w)
	e.emit(newHello())
	e.emit(newHello())
	if w.calls != 1 {
		t.Errorf("wrote %d times after a failure", w.calls)
	}
}

type failingWriter struct{ calls int }

func (w *failingWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, errors.New("pipe closed")
}

func TestStoppedEvent(t *testing.T) {
	d := &audienceDetails{AudienceChange: stream.AudienceChange{Share: "s", Approved: []string{}, Blocked: []string{}}}
	coded := &codedError{Code: "audience-change", Msg: "asks first", Details: d}
	details, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name          string
		err           error
		code, message string
		details       string
	}{
		{"coded", coded, "audience-change", "asks first", string(details)},
		{"wrapped", fmt.Errorf("starting: %w", coded), "audience-change", "starting: asks first", string(details)},
		{"plain", errors.New("no relay"), "", "no relay", ""},
	} {
		got := newStopped(c.err).Error
		if got == nil || got.Code != c.code || got.Message != c.message || string(got.Details) != c.details {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestGuestsEvent(t *testing.T) {
	st, err := access.Load("", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	open, blocked := key.NewNode().Public(), key.NewNode().Public()
	st.Allow(open)
	st.Allow(blocked)
	if _, err := st.Block(access.ID(blocked)); err != nil {
		t.Fatal(err)
	}
	ev := newGuests(st)
	if !ev.Open || len(ev.Guests) != 2 {
		t.Fatalf("%+v", ev)
	}
	got := map[string]string{}
	for _, g := range ev.Guests {
		got[g.ID] = g.Status
	}
	if got[access.ID(open)] != "open" || got[access.ID(blocked)] != "blocked" {
		t.Errorf("%v", got)
	}
	empty, _ := access.Load("", false, nil)
	if b, _ := json.Marshal(newGuests(empty)); !strings.Contains(string(b), `"guests":[]`) {
		t.Errorf("an empty list isn't []: %s", b)
	}
}

// syncBuffer is a bytes.Buffer for concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// hostRun is `potato host -events json` running in the background.
type hostRun struct {
	events chan map[string]any
	seen   []map[string]any // every event read so far
	stdin  *io.PipeWriter
	stderr *syncBuffer
	done   chan error
	cancel context.CancelFunc
}

func startHost(t *testing.T, args ...string) *hostRun {
	t.Helper()
	return startEvents(t, runHost, append([]string{"-copy=false"}, args...)...)
}

// startEvents runs run (runHost or runJoinIO) with -events json and args.
func startEvents(t *testing.T, run func(context.Context, []string, io.Reader, io.Writer, io.Writer) error, args ...string) *hostRun {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	r := &hostRun{events: make(chan map[string]any, 100), stdin: inW, stderr: &syncBuffer{}, done: make(chan error, 1), cancel: cancel}
	go func() {
		err := run(ctx, append([]string{"-events", "json"}, args...), inR, outW, r.stderr)
		outW.Close()
		r.done <- err
	}()
	go func() {
		defer close(r.events)
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				m = map[string]any{"type": "not JSON", "line": sc.Text()}
			}
			r.events <- m
		}
	}()
	t.Cleanup(func() {
		cancel()
		inR.Close()
		outR.Close()
	})
	return r
}

// next returns the next event of type typ for which ok is true, failing on
// any line that isn't JSON.
func (r *hostRun) next(t *testing.T, typ string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case m, open := <-r.events:
			if !open {
				t.Fatalf("the stream ended waiting for %s", typ)
			}
			r.seen = append(r.seen, m)
			if m["type"] == "not JSON" {
				t.Fatalf("stdout carried a line that isn't an event: %q", m["line"])
			}
			if m["type"] == typ && (ok == nil || ok(m)) {
				return m
			}
		case <-deadline:
			t.Fatalf("no %s event", typ)
		}
	}
}

// rest drains the stream after the host returned.
func (r *hostRun) rest(t *testing.T) []map[string]any {
	t.Helper()
	var all []map[string]any
	for m := range r.events {
		if m["type"] == "not JSON" {
			t.Fatalf("stdout carried a line that isn't an event: %q", m["line"])
		}
		all = append(all, m)
		r.seen = append(r.seen, m)
	}
	return all
}

func guestStatus(m map[string]any, id string) string {
	for _, g := range m["guests"].([]any) {
		if g := g.(map[string]any); g["id"] == id {
			return g["status"].(string)
		}
	}
	return ""
}

// TestHostEvents runs `potato host -share ev -events json` against a local
// relay: the stream says hello, the share and its invite, the guest list
// and the port check; a friend asking to join and the host's `allow` each
// bring a fresh guest list; stopping ends the stream. The invite never
// reaches stderr. A restart that widens what approved friends reach is
// refused with the refusal's code and details.
func TestHostEvents(t *testing.T) {
	useConfigDir(t)
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	var logs syncBuffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)

	// Create the share pinned to the local relay.
	hs := start(t, shareOpts("ev", map[string]string{"tcp": port, "udp": ""}))
	hs.keys.Region = dm.Regions[1]
	if err := saveKeys(hs.keyFile, hs.keys); err != nil {
		t.Fatal(err)
	}
	hs.Release()

	r := startHost(t, "-share", "ev")
	hello := r.next(t, "hello", nil)
	if hello["schema"] != float64(eventSchema) {
		t.Errorf("hello: %v", hello)
	}
	hosting := r.next(t, "hosting", nil)
	link, _ := hosting["invite"].(string)
	if !strings.HasPrefix(link, "potato://") || hosting["share"] != "ev" || hosting["app"] != "custom" ||
		hosting["lasting"] != true || hosting["open"] != false || fmt.Sprint(hosting["ports"]) != "[map[port:"+port+" proto:tcp]]" {
		t.Errorf("hosting: %v", hosting)
	}
	if g := r.next(t, "guests", nil); len(g["guests"].([]any)) != 0 {
		t.Errorf("guests at start: %v", g)
	}
	if p := r.next(t, "port", nil); p["accepting"] != true || p["port"] != float64(ln.Addr().(*net.TCPAddr).Port) {
		t.Errorf("port: %v", p)
	}

	// A friend asks to join.
	inv, err := invite.Parse(link)
	if err != nil {
		t.Fatalf("invite %q: %v", link, err)
	}
	srv := inv.Addr
	friend := key.NewNode()
	id := access.ID(friend.Public())
	go func() {
		c := &tailcat.Client{Server: srv, Key: friend, Logf: func(string, ...any) {}}
		defer c.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		c.Ping(ctx)
	}()
	r.next(t, "guests", func(m map[string]any) bool { return guestStatus(m, id) == "pending" })

	// The host lets them in from the console.
	if _, err := io.WriteString(r.stdin, "allow "+id+"\n"); err != nil {
		t.Fatal(err)
	}
	r.next(t, "guests", func(m map[string]any) bool { return guestStatus(m, id) == "allowed" })

	// A program's commands carry IDs and are answered by acks, after the
	// guest list they changed, instead of on stderr.
	for _, line := range []string{
		`{"id":"1","line":"kick ` + id[:6] + `"}`,
		`{"line":"list"}`, // no ID: ignored
		`{"id":"2","line":"dance"}`,
		`{"id":"3","line":"allow nobody"}`,
		// Undo the kick: the restart below needs an approved friend.
		`{"id":"4","line":"allow ` + id + `"}`,
	} {
		if _, err := io.WriteString(r.stdin, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	ack := r.next(t, "ack", nil)
	if ack["id"] != "1" || ack["friend"] != id || ack["error"] != nil || !strings.Contains(fmt.Sprint(ack["message"]), "blocked") {
		t.Errorf("kick's ack: %v", ack)
	}
	var last map[string]any // the latest guest list before the ack
	for _, m := range r.seen[:len(r.seen)-1] {
		if m["type"] == "guests" {
			last = m
		}
	}
	if last == nil || guestStatus(last, id) != "blocked" {
		t.Errorf("the ack didn't follow the guest list it changed: %v", last)
	}
	ack = r.next(t, "ack", nil)
	if e, _ := ack["error"].(map[string]any); ack["id"] != "2" || e["code"] != "unknown-command" {
		t.Errorf("unknown command's ack: %v", ack)
	}
	ack = r.next(t, "ack", nil)
	if e, _ := ack["error"].(map[string]any); ack["id"] != "3" || e["code"] != "" || !strings.Contains(fmt.Sprint(e["message"]), "no friend") {
		t.Errorf("failed allow's ack: %v", ack)
	}
	if ack = r.next(t, "ack", nil); ack["id"] != "4" || ack["friend"] != id || ack["error"] != nil {
		t.Errorf("allow's ack: %v", ack)
	}

	// The companion stops the host by closing stdin.
	r.stdin.Close()
	if err := <-r.done; err != nil {
		t.Fatalf("host: %v", err)
	}
	r.rest(t)
	checkOrder(t, r.seen, "hosting", "guests", "port")
	if last := r.seen[len(r.seen)-1]; last["error"] != nil {
		t.Errorf("the stream didn't end with a clean stop: %v", last)
	}
	for _, out := range []string{r.stderr.String(), logs.String()} {
		// The address is the secret part; the whole link contains it.
		if strings.Contains(out, string(inv.Addr)) {
			t.Errorf("the invite reached stderr:\n%s", out)
		}
	}
	if !strings.Contains(r.stderr.String(), "ready to copy") || !strings.Contains(r.stderr.String(), "allowed ") {
		t.Errorf("stderr lacks the banner or the console's answer:\n%s", r.stderr.String())
	}
	if strings.Contains(r.stderr.String(), "blocked ") || strings.Contains(r.stderr.String(), "unknown command") {
		t.Errorf("an acknowledged command was answered on stderr too:\n%s", r.stderr.String())
	}
	if !strings.Contains(logs.String(), "isn't a command with an ID") {
		t.Errorf("a command without an ID wasn't reported:\n%s", logs.String())
	}

	// stdin closed before the share is up (the companion pressing Stop
	// during startup) stops potato cleanly before it goes online.
	// A command waiting for the console is refused before stopped.
	r = startHost(t, "-share", "ev")
	if _, err := io.WriteString(r.stdin, `{"id":"9","line":"list"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	r.stdin.Close()
	if err := <-r.done; err != nil {
		t.Fatalf("host stopped during startup: %v", err)
	}
	r.rest(t)
	checkOrder(t, r.seen, "hosting", "guests", "port")
	for _, m := range r.seen {
		if m["type"] == "hosting" {
			t.Errorf("a host stopped during startup went online: %v", r.seen)
		}
	}
	if len(r.seen) < 2 || r.seen[len(r.seen)-2]["type"] != "ack" {
		t.Errorf("the waiting command wasn't answered before stopped: %v", r.seen)
	} else if e, _ := r.seen[len(r.seen)-2]["error"].(map[string]any); e["code"] != "stopping" {
		t.Errorf("the waiting command's ack: %v", r.seen[len(r.seen)-2])
	}
	if last := r.seen[len(r.seen)-1]; last["error"] != nil {
		t.Errorf("stopping during startup was reported as a failure: %v", last)
	}
	r.seen = nil

	// Sharing another port would reach the approved friend with more.
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	r = startHost(t, "-share", "ev", "-tcp", port+","+strconv.Itoa(other.Addr().(*net.TCPAddr).Port))
	err = <-r.done
	if errorCode(err) != "audience-change" {
		t.Fatalf("restart: %v", err)
	}
	rest := r.rest(t)
	checkOrder(t, r.seen, "hosting", "guests", "port")
	if len(rest) != 2 || rest[0]["type"] != "hello" || rest[1]["type"] != "stopped" {
		t.Fatalf("refusal stream: %v", rest)
	}
	e := rest[1]["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	msg, _ := e["message"].(string)
	if e["code"] != "audience-change" || strings.Contains(msg, "[audience-change]") || !strings.Contains(msg, "-keep-guests=") ||
		d["share"] != "ev" || fmt.Sprint(d["approved"]) != "["+id+"]" {
		t.Errorf("refusal: %v", e)
	}
	// The details carry the digest the message gives, which confirms the
	// change: what the companion's Keep access and start sends.
	digest, _ := d["digest"].(string)
	if !validDigest(digest) || !strings.Contains(msg, "-keep-guests="+digest) {
		t.Fatalf("refusal digest %q, message %q", digest, msg)
	}
	r = startHost(t, "-share", "ev", "-tcp", port+","+strconv.Itoa(other.Addr().(*net.TCPAddr).Port), "-keep-guests="+digest)
	r.next(t, "hosting", nil)
	r.stdin.Close()
	if err := <-r.done; err != nil {
		t.Fatalf("confirmed restart: %v", err)
	}
	r.rest(t)
}

// checkOrder checks the stream's promises: hello first, first before any
// of the after events, and exactly one stopped, last.
func checkOrder(t *testing.T, seen []map[string]any, first string, after ...string) {
	t.Helper()
	gate := false
	for i, m := range seen {
		typ, _ := m["type"].(string)
		switch {
		case i == 0 && typ != "hello":
			t.Errorf("the stream starts with %v", typ)
		case typ == first:
			gate = true
		case slices.Contains(after, typ) && !gate:
			t.Errorf("event %d, %v, came before %s", i, typ, first)
		case typ == "stopped" && i != len(seen)-1:
			t.Errorf("event %d, stopped, isn't the last of %d", i, len(seen))
		}
	}
	if len(seen) == 0 || seen[len(seen)-1]["type"] != "stopped" {
		t.Error("the stream doesn't end with stopped")
	}
}
