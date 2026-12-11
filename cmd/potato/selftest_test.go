package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
)

func TestSelfTestHostFlagConflicts(t *testing.T) {
	useConfigDir(t)
	for _, flagName := range []string{
		"share", "app", "tcp", "udp", "target", "backend",
		"key-file", "friends", "new", "restore", "keep-guests", "create-only",
	} {
		_, _, err := prepareSelfTestHost(false, map[string]bool{flagName: true})
		if err == nil || !strings.Contains(err.Error(), "-"+flagName) {
			t.Errorf("flag %s: err = %v", flagName, err)
		}
	}
}

func TestJoinTestFlagRequiresSelfTestInvite(t *testing.T) {
	useConfigDir(t)
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	link := invite.Format(ci.Addr(), "factorio", nil, []uint16{34197}, 0)
	err := runJoinIO(t.Context(), []string{"-test", link}, strings.NewReader(""), io.Discard, io.Discard)
	if errorCode(err) != codeTestUnavailable {
		t.Fatalf("got err=%v code=%q, want %q", err, errorCode(err), codeTestUnavailable)
	}
}

// TestSelfTestEndToEnd runs `potato host -selftest -events json` and `potato
// join -events json` across an in-process DERP relay, approves the friend,
// runs the `test` command, verifies the test event precedes ack with TCP/HTTP
// and 20/20 UDP packets (including 1000B payloads), and fetches the HTTP status
// page through the tunnel.
func TestSelfTestEndToEnd(t *testing.T) {
	// Binding join on 127.0.0.2 avoids colliding with the host's 127.0.0.1
	// selftest listeners on the same machine while matching the shared ports.
	if ln, err := net.Listen("tcp", "127.0.0.2:0"); err != nil {
		t.Skipf("127.0.0.2 loopback unavailable on this OS: %v", err)
	} else {
		ln.Close()
	}

	useConfigDir(t)
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	prev := testRelayRegion
	testRelayRegion = dm.Regions[1]
	t.Cleanup(func() { testRelayRegion = prev })

	host := startEvents(t, runHost, "-selftest", "-copy=false")
	hosting := host.next(t, "hosting", nil)
	// Friends need approving, as on any share.
	if hosting["app"] != apps.SelfTest || hosting["share"] != "" || hosting["lasting"] != false || hosting["open"] != false {
		t.Fatalf("hosting = %v", hosting)
	}
	link, _ := hosting["invite"].(string)
	if !strings.Contains(link, "app=selftest") {
		t.Fatalf("unexpected selftest invite: %q", link)
	}

	var tcpPort uint16
	for _, raw := range hosting["ports"].([]any) {
		ep := raw.(map[string]any)
		if ep["proto"] == "tcp" {
			tcpPort = uint16(ep["port"].(float64))
		}
	}
	if tcpPort == 0 {
		t.Fatalf("hosting missing TCP port: %v", hosting["ports"])
	}

	join := startEvents(t, runJoinIO, "-key-file", "", "-bind", "127.0.0.2", link)
	joining := join.next(t, "joining", nil)
	friendID, _ := joining["id"].(string)
	join.next(t, "waiting", func(m map[string]any) bool { return m["id"] == friendID })

	fmt.Fprintf(host.stdin, `{"id":"h1","line":"allow %s"}`+"\n", friendID)
	if ack := host.next(t, "ack", nil); ack["id"] != "h1" || ack["error"] != nil {
		t.Fatalf("host allow ack = %v", ack)
	}

	join.next(t, "forwarding", nil)

	// Send `test` command on stdin and confirm `test` arrives before `ack`.
	fmt.Fprintln(join.stdin, `{"id":"t1","line":"test"}`)
	testEv := join.next(t, "test", nil)
	if slices.ContainsFunc(join.seen, func(m map[string]any) bool { return m["type"] == "ack" && m["id"] == "t1" }) {
		t.Fatalf("ack arrived before test event: %v", join.seen)
	}
	if testEv["ok"] != true || testEv["tcpOk"] != true || testEv["udpSent"] != float64(20) || testEv["udpReceived"] != float64(20) || testEv["udpBigOk"] != true {
		t.Fatalf("unexpected test result event: %v", testEv)
	}
	ack := join.next(t, "ack", nil)
	if ack["id"] != "t1" || ack["error"] != nil {
		t.Fatalf("join test ack = %v", ack)
	}

	// Browser status page is also reachable through the forwarded TCP port.
	client := &http.Client{
		Timeout:   4 * time.Second,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.2:%d/", tcpPort))
	if err != nil {
		t.Fatalf("GET forwarded status page: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), "Potato connection test: OK") {
		t.Fatalf("unexpected status page: code=%d cache=%q body=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), string(body))
	}

	// Stopping doesn't wait for a running test: the companion kills a
	// potato that takes more than 3 seconds. The host is gone, so the test
	// would run until it times out.
	host.stdin.Close()
	if err := <-host.done; err != nil {
		t.Fatalf("host exit: %v", err)
	}
	fmt.Fprintln(join.stdin, `{"id":"t2","line":"test"}`)
	time.Sleep(300 * time.Millisecond)
	closed := time.Now()
	join.stdin.Close()
	if err := <-join.done; err != nil {
		t.Fatalf("join exit: %v", err)
	}
	if took := time.Since(closed); took > 2500*time.Millisecond {
		t.Errorf("join took %v to stop during a test", took)
	}
	joinRest := join.rest(t)
	if !slices.ContainsFunc(joinRest, func(m map[string]any) bool { return m["type"] == "stopped" && m["error"] == nil }) {
		t.Errorf("join didn't stop cleanly: %v", joinRest)
	}

	if slices.ContainsFunc(joinRest, func(m map[string]any) bool { return m["type"] == "test" }) {
		t.Errorf("a test cut short by stopping reported a result: %v", joinRest)
	}
	hostRest := host.rest(t)
	if !slices.ContainsFunc(hostRest, func(m map[string]any) bool { return m["type"] == "stopped" && m["error"] == nil }) {
		t.Errorf("host didn't stop cleanly: %v", hostRest)
	}
}
