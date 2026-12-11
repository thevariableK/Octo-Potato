package apps

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCatalogIsValid(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"factorio", "fika", "jellyfin", "minecraft"}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("catalog has %d profiles, want %d", len(all), len(want))
	}
	for i, id := range want {
		if all[i].ID != id {
			t.Errorf("profile %d = %q, want %q", i, all[i].ID, id)
		}
	}
	if _, ok := Lookup(Custom); ok {
		t.Error("custom has a profile")
	}
	if _, ok := Lookup(SelfTest); ok {
		t.Error("selftest has a profile")
	}
}

// The README's compatibility table lists every profile, so the catalog
// and what the project claims stay in step.
func TestReadmeListsEveryProfile(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, table, ok := strings.Cut(string(b), "| Game | Status |")
	if !ok {
		t.Fatal("README has no compatibility table")
	}
	table, _, _ = strings.Cut(table, "\n\n")
	for _, p := range All() {
		row := "| " + p.Name + " (`" + p.ID + "`) |"
		if !strings.Contains(table, row) {
			t.Errorf("README compatibility table has no row starting %q", row)
		}
	}
}

func TestShapes(t *testing.T) {
	fika, _ := Lookup("fika")
	factorio, _ := Lookup("factorio")
	cases := []struct {
		p        Profile
		tcp, udp []uint16
		fits     bool
		primary  uint16
	}{
		{fika, []uint16{6969}, []uint16{25565}, true, 6969},
		{fika, []uint16{7000}, []uint16{26000}, true, 7000},
		{fika, []uint16{6969}, nil, true, 6969}, // raid removed: still fits
		{fika, nil, []uint16{25565}, true, 0},   // backend removed: no primary
		{fika, []uint16{6969, 8080}, nil, false, 0},
		{fika, nil, nil, false, 0},
		{factorio, nil, []uint16{34197}, true, 34197},
		{factorio, []uint16{80}, []uint16{34197}, false, 0},
	}
	for _, c := range cases {
		if got := c.p.Fits(c.tcp, c.udp); got != c.fits {
			t.Errorf("%s.Fits(%v, %v) = %v", c.p.ID, c.tcp, c.udp, got)
		}
		port, ok := c.p.PrimaryIn(c.tcp, c.udp)
		if port != c.primary || ok != (c.primary != 0) {
			t.Errorf("%s.PrimaryIn(%v, %v) = %d, %v; want %d", c.p.ID, c.tcp, c.udp, port, ok, c.primary)
		}
	}
	if err := fika.CheckOverride("tcp", []uint16{7000}); err != nil {
		t.Error(err)
	}
	if err := fika.CheckOverride("udp", nil); err != nil {
		t.Error(err)
	}
	if err := fika.CheckOverride("tcp", []uint16{7000, 7001}); err == nil || !strings.Contains(err.Error(), "-app custom") {
		t.Errorf("two TCP ports for fika: %v", err)
	}
	if err := factorio.CheckOverride("tcp", []uint16{80}); err == nil {
		t.Error("factorio accepted a TCP port")
	}
	jf, _ := Lookup("jellyfin")
	if got := jf.URL(netip.MustParseAddrPort("127.0.0.1:8097")); got != "http://127.0.0.1:8097/" {
		t.Errorf("URL = %q", got)
	}
}

// launchy is a copy-address profile with a launch whose arguments are
// args, a JSON list's contents.
func launchy(args string) string {
	return `{"id":"demo","name":"Demo","edition":"PC","endpoints":[{"name":"game","proto":"udp","port":9}],
"primary":"game","action":{"kind":"copy-address","launch":{"executable":"demo.exe","args":[` + args + `]}},"host":"h","friend":"f","reference":"https://example.com/","status":"candidate"}`
}

func TestLaunch(t *testing.T) {
	ps, err := load(fstest.MapFS{"catalog/demo.json": {Data: []byte(launchy(`"--connect","{address}"`))}})
	if err != nil {
		t.Fatal(err)
	}
	got := ps[0].Action.Launch.Argv(netip.MustParseAddrPort("127.0.0.1:9"))
	if !slices.Equal(got, []string{"--connect", "127.0.0.1:9"}) {
		t.Fatalf("argv %q", got)
	}
	f, _ := Lookup("factorio")
	if f.Action.Launch == nil || !slices.Equal(f.Action.Launch.Args, []string{"--mp-connect", AddressArg}) {
		t.Fatalf("factorio launch: %+v", f.Action.Launch)
	}
}

func TestValidation(t *testing.T) {
	good := `{"id":"demo","name":"Demo","edition":"PC","endpoints":[{"name":"web","proto":"tcp","port":80}],
"primary":"web","action":{"kind":"open-url","path":"/"},"host":"h","friend":"f","reference":"https://example.com/","status":"candidate"}`
	if _, err := load(fstest.MapFS{"catalog/demo.json": {Data: []byte(good)}}); err != nil {
		t.Fatalf("good profile rejected: %v", err)
	}
	bad := map[string]string{
		"unknown field":   strings.Replace(good, `"status"`, `"extra":1,"status"`, 1),
		"bad id":          strings.Replace(good, `"id":"demo"`, `"id":"Demo"`, 1),
		"custom id":       strings.Replace(good, `"id":"demo"`, `"id":"custom"`, 1),
		"selftest id":     strings.Replace(good, `"id":"demo"`, `"id":"selftest"`, 1),
		"no endpoints":    strings.Replace(good, `[{"name":"web","proto":"tcp","port":80}]`, `[]`, 1),
		"bad proto":       strings.Replace(good, `"proto":"tcp"`, `"proto":"sctp"`, 1),
		"port too big":    strings.Replace(good, `"port":80`, `"port":70000`, 1),
		"port zero":       strings.Replace(good, `"port":80`, `"port":0`, 1),
		"bad primary":     strings.Replace(good, `"primary":"web"`, `"primary":"api"`, 1),
		"udp url":         strings.Replace(good, `"proto":"tcp"`, `"proto":"udp"`, 1),
		"absolute url":    strings.Replace(good, `"path":"/"`, `"path":"https://evil.example/"`, 1),
		"host-relative":   strings.Replace(good, `"path":"/"`, `"path":"//evil.example/"`, 1),
		"userinfo":        strings.Replace(good, `"path":"/"`, `"path":"/@evil"`, 1),
		"launch with url": strings.Replace(good, `"path":"/"`, `"path":"/","launch":{"executable":"demo.exe","args":["--connect","{address}"]}`, 1),
		"launch no addr":  launchy(`"--connect"`),
		"launch two addr": launchy(`"{address}","{address}"`),
		"launch free arg": launchy(`"--connect","{address}","C:\evil.dll"`),
		"launch shell":    launchy(`"--connect","{address}; calc"`),
		"launch exe path": strings.Replace(launchy(`"{address}"`), `"demo.exe"`, `"..\demo.exe"`, 1),
		"unknown action":  strings.Replace(good, `"open-url"`, `"run"`, 1),
		"http reference":  strings.Replace(good, `https://example.com/`, `http://example.com/`, 1),
		"bad status":      strings.Replace(good, `"candidate"`, `"works"`, 1),
		"no instructions": strings.Replace(good, `"friend":"f"`, `"friend":""`, 1),
		"duplicate endpoint": strings.Replace(good, `[{"name":"web","proto":"tcp","port":80}]`,
			`[{"name":"web","proto":"tcp","port":80},{"name":"web","proto":"udp","port":81}]`, 1),
		"repeated pair": strings.Replace(good, `[{"name":"web","proto":"tcp","port":80}]`,
			`[{"name":"web","proto":"tcp","port":80},{"name":"alt","proto":"tcp","port":80}]`, 1),
	}
	for name, data := range bad {
		if _, err := load(fstest.MapFS{"catalog/demo.json": {Data: []byte(data)}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := load(fstest.MapFS{"catalog/other.json": {Data: []byte(good)}}); err == nil {
		t.Error("file name not matching the id accepted")
	}
}

func TestRevision(t *testing.T) {
	r := Revision()
	if len(r) != 12 || r != revisionOf(All()) {
		t.Fatalf("revision %q", r)
	}
	// It follows the content, not the file layout.
	changed := All()
	changed[0].Status = StatusTested
	if revisionOf(changed) == r {
		t.Error("revision ignores a changed status")
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"fika", "a", "my-app2", strings.Repeat("a", 32)} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "-a", "A", "a_b", "a b", strings.Repeat("a", 33), "a/../b"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}
