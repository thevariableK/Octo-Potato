package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fixture is shaped like a LauncherSettings.json the Tushonka launcher
// writes (SPTushonka.Core/Configuration/LauncherSettings.cs), with one
// server the user added by hand.
const fixture = `{
  "Servers": [
    {
      "Name": "Bob's box",
      "IpAddress": "10.0.0.5:6969",
      "ServerId": "1764460000"
    }
  ],
  "StartLocation": { "X": 120, "Y": 80 },
  "StartSize": { "Height": 720, "Width": 1280 },
  "FirstRun": false,
  "EnableGamePath": false,
  "GamePath": "C:\\Games\\SPT & co",
  "CloseToTray": false,
  "MinimizeOnLaunch": true,
  "CloseOnGameStart": false,
  "AlwaysTop": false,
  "UseBackground": true,
  "ClearCacheOnLaunch": false,
  "AutoConnectLastProfile": true,
  "PreferredProfile": { "ServerId": "1764460000", "ProfileId": "abc123" },
  "LastUsernames": { "1764460000": "player1" },
  "ExcludeFromCleanup": [],
  "Language": "en",
  "LinuxSettings": { "WinePrefix": "" },
  "DebugLogging": false,
  "SomeFutureSetting": 1.50
}`

func writeFixture(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "SPT", "SPT_Runtime", "user", "Launcher")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "LauncherSettings.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func decode(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("written file isn't valid JSON (the launcher would reset everything): %v", err)
	}
	return m
}

func servers(t *testing.T, path string) []Server {
	t.Helper()
	var v struct{ Servers []Server }
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v.Servers
}

var ours = Server{Name: "potato: abc1234567", IpAddress: "127.0.0.1:6969", ServerId: "potato-abc1234567"}

func TestFind(t *testing.T) {
	p := writeFixture(t, fixture)
	runtime := filepath.Dir(filepath.Dir(filepath.Dir(p)))
	spt := filepath.Dir(runtime)
	for _, c := range []string{spt, runtime, p} {
		got, err := Find("", filepath.Join(t.TempDir(), "nope"), c)
		if err != nil || got != p {
			t.Errorf("Find(%q) = %q, %v; want %q", c, got, err, p)
		}
	}
	if _, err := Find(t.TempDir()); err != ErrNotFound {
		t.Errorf("Find(empty dir) err = %v, want ErrNotFound", err)
	}
}

func TestAddPreservesEverythingElse(t *testing.T) {
	p := writeFixture(t, fixture)
	before := decode(t, p)

	ch, err := Add(p, ours, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Added) != 1 || ch.Backup == "" {
		t.Fatalf("change = %+v", ch)
	}
	after := decode(t, p)
	for k, v := range before {
		if k == "Servers" {
			continue
		}
		if !reflect.DeepEqual(after[k], v) {
			t.Errorf("setting %q changed: %v -> %v", k, v, after[k])
		}
	}
	if len(after) != len(before) {
		t.Errorf("settings keys %d -> %d", len(before), len(after))
	}
	got := servers(t, p)
	if len(got) != 2 || got[0].ServerId != "1764460000" || got[1] != ours {
		t.Fatalf("servers = %+v", got)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), `\u0026`) {
		t.Error("escaped & in the written file; keep it readable like the launcher does")
	}

	// The backup holds the original file exactly.
	orig, _ := os.ReadFile(BackupPath(p))
	if string(orig) != fixture {
		t.Error("backup doesn't match the original settings")
	}
}

func TestAddIsIdempotentAndUpdates(t *testing.T) {
	p := writeFixture(t, fixture)
	if _, err := Add(p, ours, false); err != nil {
		t.Fatal(err)
	}
	firstBackup, _ := os.ReadFile(BackupPath(p))
	ch, err := Add(p, ours, false)
	if err != nil || ch.Changed() {
		t.Fatalf("second Add changed things: %+v, %v", ch, err)
	}
	moved := ours
	moved.IpAddress = "127.0.0.2:7000"
	ch, err = Add(p, moved, false)
	if err != nil || len(ch.Updated) != 1 || len(ch.Added) != 0 {
		t.Fatalf("update: %+v, %v", ch, err)
	}
	if got := servers(t, p); len(got) != 2 || got[1] != moved {
		t.Fatalf("servers = %+v", got)
	}
	// Later edits don't replace the original backup.
	if b, _ := os.ReadFile(BackupPath(p)); string(b) != string(firstBackup) {
		t.Error("backup overwritten by a later edit")
	}
}

func TestRemoveOnlyOurs(t *testing.T) {
	p := writeFixture(t, fixture)
	Add(p, ours, false)
	other := ours
	other.ServerId, other.Name, other.IpAddress = "potato-ffff000000", "potato: ffff000000", "127.0.0.2:6969"
	Add(p, other, false)

	ch, err := Remove(p, false)
	if err != nil || len(ch.Removed) != 2 {
		t.Fatalf("Remove: %+v, %v", ch, err)
	}
	got := servers(t, p)
	if len(got) != 1 || got[0].ServerId != "1764460000" {
		t.Fatalf("user's own server lost: %+v", got)
	}
	if ch, _ := Remove(p, false); ch.Changed() {
		t.Error("second Remove changed things")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	p := writeFixture(t, fixture)
	ch, err := Add(p, ours, true)
	if err != nil || len(ch.Added) != 1 {
		t.Fatalf("dry run: %+v, %v", ch, err)
	}
	if b, _ := os.ReadFile(p); string(b) != fixture {
		t.Error("dry run modified the settings")
	}
	if _, err := os.Stat(BackupPath(p)); !os.IsNotExist(err) {
		t.Error("dry run wrote a backup")
	}
}

func TestRefusesBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"broken json":   `{"Servers": [`,
		"empty":         ``,
		"null":          `null`,
		"weird servers": `{"Servers": {"a": 1}}`,
	} {
		p := writeFixture(t, body)
		if _, err := Add(p, ours, false); err == nil {
			t.Errorf("%s: Add succeeded", name)
		}
		if b, _ := os.ReadFile(p); string(b) != body {
			t.Errorf("%s: file was modified", name)
		}
	}
	if _, err := Add(filepath.Join(t.TempDir(), "LauncherSettings.json"), ours, false); err == nil || !strings.Contains(err.Error(), "start the SPT launcher once") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := Add(writeFixture(t, fixture), Server{ServerId: "1234"}, false); err == nil {
		t.Error("Add accepted an entry potato couldn't later remove")
	}
}

func TestBOMAndNoServers(t *testing.T) {
	p := writeFixture(t, "\xef\xbb\xbf"+`{"Language": "de"}`)
	if _, err := Add(p, ours, false); err != nil {
		t.Fatal(err)
	}
	m := decode(t, p)
	if m["Language"] != "de" {
		t.Errorf("Language = %v", m["Language"])
	}
	if got := servers(t, p); len(got) != 1 || got[0] != ours {
		t.Fatalf("servers = %+v", got)
	}
}
