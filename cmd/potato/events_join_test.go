package main

import (
	"fmt"
	"log"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"

	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/session"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestConnectionEvent(t *testing.T) {
	ev := newConnection(session.Status{State: session.Direct, Path: "198.51.100.7:41641", Latency: 23 * time.Millisecond, Reconnects: 2})
	if ev != (connectionEvent{Type: "connection", State: "direct", Path: "198.51.100.7:41641", LatencyMs: 23, Reconnects: 2}) {
		t.Errorf("direct: %+v", ev)
	}
	// A lost link keeps no stale path.
	ev = newConnection(session.Status{State: session.Lost, Path: "198.51.100.7:41641", Latency: time.Second})
	if ev.State != "lost" || ev.Path != "" || ev.LatencyMs != 0 {
		t.Errorf("lost: %+v", ev)
	}
}

// The session's state names are the stream's connection states.
func TestConnectionStates(t *testing.T) {
	for st, want := range map[session.State]string{
		session.Connecting: stream.StateConnecting,
		session.Relayed:    stream.StateRelayed,
		session.Direct:     stream.StateDirect,
		session.Lost:       stream.StateLost,
	} {
		if st.String() != want {
			t.Errorf("session state %q isn't the stream's %q", st, want)
		}
	}
}

func TestForwardingEvent(t *testing.T) {
	ev := newForwarding(netip.MustParseAddr("127.0.0.1"), []uint16{6969}, []uint16{25565})
	got := fmt.Sprint(ev.Addresses)
	if got != "[{tcp 6969 127.0.0.1:6969} {udp 25565 127.0.0.1:25565}]" {
		t.Errorf("%s", got)
	}
	if e := endpoints(nil, nil); e == nil || len(e) != 0 {
		t.Errorf("no ports: %#v", e)
	}
}

// TestJoinEvents runs `potato join -events json` against a host on a local
// relay: hello, joining with this friend's ID, waiting until the host
// approves, connected, forwarding with the local address; closing stdin
// ends the stream with a clean stop. Refusals carry stable codes.
func TestJoinEvents(t *testing.T) {
	useConfigDir(t)
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	var logs syncBuffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	hs := start(t, shareOpts("j", map[string]string{"tcp": "7777", "udp": ""}))
	t.Cleanup(hs.Release)
	srv := &tailcat.Server{
		Key: hs.keys.Node, PresharedKey: hs.keys.PSK, Region: dm.Regions[1],
		AllowClient: hs.store.Allow, Logf: func(string, ...any) {},
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	link := invite.Format(srv.TailcatAddr(), "custom", []uint16{7777}, nil, 0)
	local := freePort(t)
	port := strconv.Itoa(int(local))

	r := startEvents(t, runJoinIO, "-key-file", "", "-spt", "off", "-tcp", port, "-udp", "", link)
	r.next(t, "hello", nil)
	joining := r.next(t, "joining", nil)
	id, _ := joining["id"].(string)
	if id == "" || joining["hostId"] != hostID(srv.TailcatAddr()) || joining["app"] != "custom" ||
		joining["lasting"] != false || fmt.Sprint(joining["ports"]) != "[map[port:"+port+" proto:tcp]]" {
		t.Errorf("joining: %v", joining)
	}
	r.next(t, "waiting", func(m map[string]any) bool { return m["id"] == id })
	if _, err := hs.store.Approve(id, ""); err != nil {
		t.Fatal(err)
	}
	r.next(t, "connection", func(m map[string]any) bool { return m["state"] == "connected" })
	fwd := r.next(t, "forwarding", nil)
	if fmt.Sprint(fwd["addresses"]) != "[map[address:127.0.0.1:"+port+" port:"+port+" proto:tcp]]" {
		t.Errorf("forwarding: %v", fwd)
	}

	// The companion stops the join by closing stdin.
	r.stdin.Close()
	if err := <-r.done; err != nil {
		t.Fatalf("join: %v", err)
	}
	r.rest(t)
	checkOrder(t, r.seen, "joining", "waiting", "connection", "forwarding")
	if last := r.seen[len(r.seen)-1]; last["error"] != nil {
		t.Errorf("the stream didn't end with a clean stop: %v", last)
	}
	if !strings.Contains(r.stderr.String(), "Point your app at") {
		t.Errorf("stderr lacks the next step:\n%s", r.stderr.String())
	}
	if strings.Contains(logs.String(), string(srv.TailcatAddr())) {
		t.Errorf("the invite reached the log:\n%s", logs.String())
	}

	// Refusals: each ends the stream with its code, if it has one.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for _, c := range []struct {
		name, code string
		args       []string
	}{
		{"bad invite", "invite-invalid", []string{"-key-file", "", "potato://join/nonsense"}},
		// A bad flag isn't the invite's fault: no code, just the message.
		{"bad -tcp", "", []string{"-key-file", "", "-tcp", "abc", link}},
		{"port in use", "port-busy", []string{"-key-file", "", "-spt", "off", "-tcp", strconv.Itoa(busy.Addr().(*net.TCPAddr).Port), "-udp", "", link}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := startEvents(t, runJoinIO, c.args...)
			if err := <-r.done; errorCode(err) != c.code {
				t.Fatalf("err = %v", err)
			}
			rest := r.rest(t)
			checkOrder(t, rest, "joining")
			e, _ := rest[len(rest)-1]["error"].(map[string]any)
			if e["code"] != c.code || strings.Contains(fmt.Sprint(e["message"]), "["+c.code+"]") {
				t.Errorf("stopped: %v", rest[len(rest)-1])
			}
			// A port refusal names the port, for a program to show.
			if c.code == "port-busy" {
				d, _ := e["details"].(map[string]any)
				port := float64(busy.Addr().(*net.TCPAddr).Port)
				if d["proto"] != "tcp" || d["port"] != port || d["bind"] != "127.0.0.1" {
					t.Errorf("port-busy details: %v", e["details"])
				}
			}
		})
	}

}
