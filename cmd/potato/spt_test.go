package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/launcher"
)

func sptFolder(t *testing.T) (dir, settings string) {
	t.Helper()
	dir = t.TempDir()
	settings = filepath.Join(dir, "SPT_Runtime", "user", "Launcher", "LauncherSettings.json")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	if err := os.WriteFile(settings, []byte(`{"Servers": [], "Language": "en"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, settings
}

func readServers(t *testing.T, settings string) []launcher.Server {
	t.Helper()
	var v struct{ Servers []launcher.Server }
	b, _ := os.ReadFile(settings)
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v.Servers
}

// fakeLauncher makes launcherRunning report open's state.
func fakeLauncher(t *testing.T, open *atomic.Bool) {
	t.Helper()
	old, oldPoll := launcherRunning, launcherPoll
	launcherRunning = func() (bool, error) { return open.Load(), nil }
	launcherPoll = 5 * time.Millisecond
	t.Cleanup(func() { launcherRunning, launcherPoll = old, oldPoll })
}

var backend = netip.MustParseAddrPort("127.0.0.1:6969")

func needDetection(t *testing.T) {
	if !launcher.CanDetectRunning {
		t.Skip("launcher detection is Windows-only")
	}
}

func TestSetupLauncher(t *testing.T) {
	needDetection(t)
	var open atomic.Bool
	fakeLauncher(t, &open)
	dir, settings := sptFolder(t)
	if added, _ := setupLauncher(t.Context(), os.Stdout, nil, dir, "abc1234567", backend); !added {
		t.Fatal("setupLauncher reported failure")
	}
	got := readServers(t, settings)
	if len(got) != 1 || got[0].IpAddress != "127.0.0.1:6969" || got[0].ServerId != "potato-abc1234567" {
		t.Fatalf("servers = %+v", got)
	}
	// A second click changes nothing.
	b, _ := os.ReadFile(settings)
	setupLauncher(t.Context(), os.Stdout, nil, dir, "abc1234567", backend)
	if b2, _ := os.ReadFile(settings); string(b2) != string(b) {
		t.Error("second setup rewrote the settings")
	}
	// remove (with flags after the subcommand) takes it back out.
	if err := runLauncherCmd([]string{"remove", "-spt", dir}); err != nil {
		t.Fatal(err)
	}
	if got := readServers(t, settings); len(got) != 0 {
		t.Fatalf("remove left %+v", got)
	}
}

func TestSetupLauncherWaitsForLauncherToClose(t *testing.T) {
	needDetection(t)
	var open atomic.Bool
	open.Store(true)
	fakeLauncher(t, &open)
	dir, settings := sptFolder(t)
	added, wait := setupLauncher(t.Context(), os.Stdout, nil, dir, "abc1234567", backend)
	if added || wait == nil {
		t.Fatalf("added=%v wait=%v while the launcher is open", added, wait)
	}
	time.Sleep(30 * time.Millisecond)
	if got := readServers(t, settings); len(got) != 0 {
		t.Fatal("edited the settings while the launcher was open")
	}
	open.Store(false) // the friend closes the launcher
	select {
	case <-wait:
	case <-time.After(5 * time.Second):
		t.Fatal("never added the server after the launcher closed")
	}
	if got := readServers(t, settings); len(got) != 1 {
		t.Fatalf("servers = %+v", got)
	}
}

func TestSetupLauncherWaitStopsWithJoin(t *testing.T) {
	needDetection(t)
	var open atomic.Bool
	open.Store(true)
	fakeLauncher(t, &open)
	dir, settings := sptFolder(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, wait := setupLauncher(ctx, os.Stdout, nil, dir, "abc1234567", backend)
	cancel() // the friend quits potato
	select {
	case <-wait:
	case <-time.After(5 * time.Second):
		t.Fatal("background wait outlived the join")
	}
	open.Store(false)
	time.Sleep(30 * time.Millisecond)
	if got := readServers(t, settings); len(got) != 0 {
		t.Fatal("edited the settings after the join ended")
	}
}

func TestSetupLauncherNeverFailsJoin(t *testing.T) {
	var open atomic.Bool
	fakeLauncher(t, &open)
	if added, _ := setupLauncher(t.Context(), os.Stdout, nil, "off", "x", backend); added {
		t.Error("off should skip setup")
	}
	if added, _ := setupLauncher(t.Context(), os.Stdout, nil, t.TempDir(), "x", backend); added {
		t.Error("missing settings reported success")
	}
	dir, settings := sptFolder(t)
	os.WriteFile(settings, []byte("{broken"), 0o600)
	if added, _ := setupLauncher(t.Context(), os.Stdout, nil, dir, "x", backend); added {
		t.Error("broken settings reported success")
	}
	if b, _ := os.ReadFile(settings); string(b) != "{broken" {
		t.Error("broken settings were modified")
	}
}

func TestLauncherCmdArgs(t *testing.T) {
	var open atomic.Bool
	fakeLauncher(t, &open)
	dir, _ := sptFolder(t)
	for _, args := range [][]string{
		{"-spt", dir, "add"},
		{"remove", "extra", "-spt", dir},
	} {
		if err := runLauncherCmd(args); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
	if err := runLauncherCmd([]string{"remove", "-dry-run", "-spt", dir}); err != nil {
		t.Errorf("remove -dry-run: %v", err)
	}
	if launcher.CanDetectRunning {
		open.Store(true)
		if err := runLauncherCmd([]string{"remove", "-spt", dir}); err == nil {
			t.Error("remove edited while the launcher was open")
		}
	}
}
