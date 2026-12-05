package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/lists"
)

func TestLaunchConfig(t *testing.T) {
	useConfigDir(t)
	dir := t.TempDir()
	factorio, _ := apps.Lookup("factorio")
	exe := filepath.Join(dir, exeName(factorio)) // factorio.exe on Windows
	other := filepath.Join(dir, "game.bin")
	for _, f := range []string{exe, other} {
		if err := os.WriteFile(f, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := runLaunchCmd(args, &out)
		return out.String(), err
	}

	if out, err := run(); err != nil || !strings.Contains(out, "factorio") || !strings.Contains(out, "not set") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if out, err := run("set", "factorio", exe); err != nil || strings.Contains(out, "note:") {
		t.Fatalf("set: %v\n%s", err, out)
	}
	if out, err := run("set", "factorio", other); err != nil || !strings.Contains(out, "usually "+exeName(factorio)) {
		t.Fatalf("set another name: %v\n%s", err, out)
	}
	for name, args := range map[string][]string{
		"no launch":  {"set", "jellyfin", exe},
		"unknown":    {"set", "nope", exe},
		"missing":    {"set", "factorio", filepath.Join(dir, "gone.exe")},
		"a folder":   {"set", "factorio", dir},
		"no program": {"set", "factorio"},
		"bad verb":   {"start"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	out, err := run("list", "-json")
	if err != nil {
		t.Fatal(err)
	}
	var l lists.Launches
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l.Apps, func(a lists.Launch) bool { return a.App == "factorio" })
	if l.Schema != listSchema || i < 0 || l.Apps[i].Path != other || l.Apps[i].Executable != exeName(factorio) {
		t.Fatalf("list -json: %+v", l)
	}

	if _, err := run("clear", "factorio"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("clear", "factorio"); err == nil {
		t.Error("cleared twice")
	}
	if err := os.WriteFile(launchConfigFile(), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("a newer config: %v", err)
	}
}

// Starting a program fails with why, never where it is.
func TestPathless(t *testing.T) {
	dir := t.TempDir()
	gone := filepath.Join(dir, "gone")
	_, startErr := startApp(gone, nil)
	for _, err := range []error{
		startErr,
		&exec.Error{Name: gone, Err: exec.ErrNotFound},
		fmt.Errorf("start: %w", &exec.Error{Name: gone, Err: &os.PathError{Op: "stat", Path: gone, Err: os.ErrNotExist}}),
	} {
		if err == nil {
			t.Fatal("a missing program started")
		}
		if got := pathless(err).Error(); strings.Contains(got, dir) {
			t.Errorf("%v -> %q", err, got)
		}
	}
}

// TestHelperGame is the application the launch tests start: this test
// binary, which writes its arguments to POTATO_GAME_OUT and then exits
// with code 3 ("exit3"), or waits for POTATO_GAME_OUT.stop ("wait") and
// writes POTATO_GAME_OUT.done before it exits.
func TestHelperGame(t *testing.T) {
	mode, out := os.Getenv("POTATO_GAME_HELPER"), os.Getenv("POTATO_GAME_OUT")
	if mode == "" || out == "" {
		t.Skip("the launch tests' application")
	}
	args := os.Args
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[i+1:]
	}
	os.WriteFile(out, []byte(strings.Join(args, " ")), 0o600)
	switch mode {
	case "exit3":
		os.Exit(3)
	case "wait":
		for range 600 {
			if fileExists(out + ".stop") {
				os.WriteFile(out+".done", nil, 0o600)
				os.Exit(0)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	os.Exit(1)
}

// fakeGame makes launches start TestHelperGame in mode, set as the
// program for Factorio. It returns the file the game writes its
// arguments to.
func fakeGame(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runLaunchCmd([]string{"set", "factorio", exe}, &out); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "game.txt")
	t.Setenv("POTATO_GAME_HELPER", mode)
	t.Setenv("POTATO_GAME_OUT", f)
	launchPrefix = []string{"-test.run=^TestHelperGame$", "--"}
	t.Cleanup(func() {
		launchPrefix = nil
		// A waiting game left by a failed test ends now, not 30s later.
		os.WriteFile(f+".stop", nil, 0o600)
	})
	return f
}

func waitForFile(t *testing.T, f string) string {
	t.Helper()
	for range 400 {
		if b, err := os.ReadFile(f); err == nil && len(b) > 0 {
			return string(b)
		}
		if fileExists(f) && strings.HasSuffix(f, ".done") {
			return ""
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", filepath.Base(f))
	return ""
}

// TestJoinLaunch starts the invite's app through `potato join -events
// json`: the launch command once the ports forward, and -launch. The
// app's exit ends the join; stopping the join leaves the app running; an
// app that can't start ends the join with launch-failed.
func TestJoinLaunch(t *testing.T) {
	useConfigDir(t)
	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	hs := start(t, shareOpts("f", map[string]string{"tcp": "7777", "udp": ""}))
	t.Cleanup(hs.Release)
	srv := &tailcat.Server{
		Key: hs.keys.Node, PresharedKey: hs.keys.PSK, Region: dm.Regions[1],
		AllowClient: hs.store.Allow, Logf: func(string, ...any) {},
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	port := freePorts(t, 1)[0]
	link := invite.Format(srv.TailcatAddr(), "factorio", nil, []uint16{port}, 0)
	address := fmt.Sprintf("127.0.0.1:%d", port)

	// approve lets the join in once its request reaches the host.
	approve := func(t *testing.T, r *hostRun) {
		t.Helper()
		id := r.next(t, "joining", nil)["id"]
		r.next(t, "waiting", func(m map[string]any) bool { return m["id"] == id })
		if _, err := hs.store.Approve(id.(string), ""); err != nil {
			t.Fatal(err)
		}
	}
	// forwarding joins and waits until the ports forward.
	forwarding := func(t *testing.T, args ...string) *hostRun {
		t.Helper()
		r := startEvents(t, runJoinIO, append([]string{"-key-file", ""}, append(args, link)...)...)
		approve(t, r)
		r.next(t, "forwarding", nil)
		return r
	}
	command := func(r *hostRun, id string) {
		fmt.Fprintf(r.stdin, `{"id":%q,"line":"launch"}`+"\n", id)
	}
	errCode := func(m map[string]any) any {
		e, _ := m["error"].(map[string]any)
		return e["code"]
	}

	t.Run("command", func(t *testing.T) {
		r := forwarding(t)
		command(r, "1")
		if ack := r.next(t, "ack", nil); ack["id"] != "1" || errCode(ack) != codeLaunchUnset {
			t.Fatalf("launch with no program: %v", ack)
		}
		out := fakeGame(t, "wait")
		command(r, "2")
		r.next(t, "launch", func(m map[string]any) bool { return m["state"] == "started" && m["app"] == "factorio" })
		if ack := r.next(t, "ack", nil); ack["id"] != "2" || ack["error"] != nil {
			t.Fatalf("launch: %v", ack)
		}
		command(r, "3")
		if ack := r.next(t, "ack", nil); ack["id"] != "3" || errCode(ack) != codeLaunchRunning {
			t.Fatalf("second launch: %v", ack)
		}
		if got := waitForFile(t, out); got != "--mp-connect "+address {
			t.Fatalf("the game got %q", got)
		}

		// Stopping the join leaves the game running.
		r.stdin.Close()
		if err := <-r.done; err != nil {
			t.Fatal(err)
		}
		r.rest(t)
		if err := os.WriteFile(out+".stop", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		waitForFile(t, out+".done")
	})

	t.Run("exit ends the join", func(t *testing.T) {
		fakeGame(t, "exit3")
		r := forwarding(t, "-launch")
		exited := r.next(t, "launch", func(m map[string]any) bool { return m["state"] == "exited" })
		if exited["code"] != float64(3) {
			t.Errorf("exited: %v", exited)
		}
		if err := <-r.done; err != nil {
			t.Fatalf("join: %v", err)
		}
		rest := r.rest(t)
		if last := rest[len(rest)-1]; last["type"] != "stopped" || last["error"] != nil {
			t.Errorf("the join didn't stop cleanly: %v", last)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		notProgram := filepath.Join(t.TempDir(), "factorio.exe")
		// Executable on Unix, so only starting it fails.
		if err := os.WriteFile(notProgram, []byte("not a program"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name, code, program string
			args                []string
		}{
			// Before connecting: nothing is joined.
			{"no program", codeLaunchUnset, "", []string{"-launch", link}},
			{"not launchable", codeLaunchUnavailable, "",
				[]string{"-launch", invite.Format(srv.TailcatAddr(), "custom", nil, []uint16{port}, 0)}},
			// After forwarding: the ports are released.
			{"bad program", codeLaunchFailed, notProgram, []string{"-launch", link}},
		} {
			t.Run(c.name, func(t *testing.T) {
				useConfigDir(t)
				if c.program != "" {
					var out strings.Builder
					if err := runLaunchCmd([]string{"set", "factorio", c.program}, &out); err != nil {
						t.Fatal(err)
					}
				}
				r := startEvents(t, runJoinIO, append([]string{"-key-file", ""}, c.args...)...)
				if c.code == codeLaunchFailed {
					approve(t, r)
					failed := r.next(t, "launch", func(m map[string]any) bool { return m["state"] == "failed" })
					if msg := fmt.Sprint(failed["message"]); strings.Contains(msg, filepath.Dir(notProgram)) || !strings.Contains(msg, "couldn't start Factorio") {
						t.Errorf("failed: %v", failed)
					}
				}
				if err := <-r.done; errorCode(err) != c.code {
					t.Fatalf("err = %v", err)
				}
				rest := r.rest(t)
				if last := rest[len(rest)-1]; errCode(last) != c.code {
					t.Errorf("stopped: %v", last)
				}
				// The program's path is the friend's own: not in events.
				if b, _ := json.Marshal(append(r.seen, rest...)); strings.Contains(string(b), filepath.Base(filepath.Dir(filepath.Dir(notProgram)))) {
					t.Errorf("an event names the program's folder: %s", b)
				}
			})
		}
		// The failed launch freed its port.
		if uc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)}); err != nil {
			t.Errorf("the port is still held: %v", err)
		} else {
			uc.Close()
		}
	})
}

// A failing launch marks gameLaunch closed so a second launch command
// receives codeStopping rather than attempting to launch again.
func TestGameLaunchFailMarksClosed(t *testing.T) {
	useConfigDir(t)
	notProgram := filepath.Join(t.TempDir(), "factorio.exe")
	if err := os.WriteFile(notProgram, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runLaunchCmd([]string{"set", "factorio", notProgram}, &out); err != nil {
		t.Fatal(err)
	}
	p, ok := apps.Lookup("factorio")
	if !ok {
		t.Fatal("factorio missing from catalog")
	}
	var evBuf bytes.Buffer
	ev := newEvents(&evBuf)
	g := &gameLaunch{ev: ev, end: func(error) {}}
	g.setApp(&p)
	g.setReady(netip.MustParseAddrPort("127.0.0.1:34197"))

	a1, ended1, _ := g.start()
	if a1.code != codeLaunchFailed || ended1 == nil {
		t.Fatalf("first start: answer=%+v ended=%v, want launch-failed", a1, ended1)
	}
	a2, ended2, _ := g.start()
	if a2.code != codeStopping || ended2 != nil {
		t.Fatalf("second start after fail: answer=%+v ended=%v, want codeStopping", a2, ended2)
	}
}
