package main

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/thevariableK/literate-octo-potato/internal/launcher"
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

func TestSetupLauncher(t *testing.T) {
	if running, _ := launcher.Running(); running {
		t.Skip("the SPT launcher is running on this machine")
	}
	dir, settings := sptFolder(t)
	backend := netip.MustParseAddrPort("127.0.0.1:6969")
	if !setupLauncher(dir, "abc1234567", backend) {
		t.Fatal("setupLauncher reported failure")
	}
	var v struct{ Servers []launcher.Server }
	b, _ := os.ReadFile(settings)
	json.Unmarshal(b, &v)
	if len(v.Servers) != 1 || v.Servers[0].IpAddress != "127.0.0.1:6969" || v.Servers[0].ServerId != "potato-abc1234567" {
		t.Fatalf("servers = %+v", v.Servers)
	}
	// Running it again (a second click) changes nothing.
	if !setupLauncher(dir, "abc1234567", backend) {
		t.Fatal("second setup failed")
	}
	b2, _ := os.ReadFile(settings)
	if string(b2) != string(b) {
		t.Error("second setup rewrote the settings")
	}

	// remove takes it back out.
	if err := runLauncherCmd([]string{"-spt", dir, "remove"}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(settings)
	json.Unmarshal(b, &v)
	if len(v.Servers) != 0 {
		t.Fatalf("remove left %+v", v.Servers)
	}
}

func TestSetupLauncherNeverFailsJoin(t *testing.T) {
	backend := netip.MustParseAddrPort("127.0.0.1:6969")
	if setupLauncher("off", "x", backend) {
		t.Error("off should skip setup")
	}
	if setupLauncher(t.TempDir(), "x", backend) {
		t.Error("missing settings reported success")
	}
	dir, settings := sptFolder(t)
	os.WriteFile(settings, []byte("{broken"), 0o600)
	if setupLauncher(dir, "x", backend) {
		t.Error("broken settings reported success")
	}
	if b, _ := os.ReadFile(settings); string(b) != "{broken" {
		t.Error("broken settings were modified")
	}
}

func TestLauncherCmdUsage(t *testing.T) {
	if err := runLauncherCmd([]string{"-spt", t.TempDir(), "add"}); err == nil {
		t.Error("unknown subcommand accepted")
	}
}
