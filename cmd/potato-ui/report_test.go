package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/compat"
)

func TestRedactReport(t *testing.T) {
	names := []string{"Desktop-7QX", "kestrel", "al", ""}
	// Home folders, spelled so that this file holds none.
	win, linux, mac := `C:\`+"Users"+`\`, "/"+"home/", "/"+"Users/"
	for _, c := range []struct{ in, want string }{
		{"join potato://join/tcABCDEF?app=factorio now", "join potato://join/[hidden] now"},
		{"connecting to tcAbCdEfGhIjKlMnOpQrStUvWx_-12", "connecting to tc[hidden]"},
		{"approved 0a1b2c3d4e (Alice)", "approved [id] (Alice)"},
		{"saved " + win + `kestrel\AppData\x.json`, "saved " + win + `[user]\AppData\x.json`},
		// A folder name may have spaces: all of it goes, up to the next
		// separator.
		{`saved c:/users/Someone Else/x`, `saved c:/users/[user]/x`},
		{"read " + linux + "robin/.config and " + mac + "sam/Library", "read " + linux + "[user]/.config and " + mac + "[user]/Library"},
		{"direct path via 203.0.113.7:41641", "direct path via [address]:41641"},
		{"forwarding 127.0.0.1:34197 and 0.0.0.0:7777", "forwarding 127.0.0.1:34197 and 0.0.0.0:7777"},
		{"via [2001:db8::17]:41641 and fe80::1%eth0", "via [address]:41641 and [address]"},
		{"local [::1]:80 at 15:04:05", "local [::1]:80 at 15:04:05"},
		{"on DESKTOP-7qx, KESTREL's game; also alpha", "on [name], [name]'s game; also alpha"},
		{"build v1.2.3 caught up", "build v1.2.3 caught up"},
	} {
		if got := redactReport(c.in, names); got != c.want {
			t.Errorf("redactReport(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

type fakeSaver struct {
	path  string
	err   error
	names []string
}

func (f *fakeSaver) SaveReport(name string) (string, error) {
	f.names = append(f.names, name)
	return f.path, f.err
}

// infoRunner is a runner that can say which potato it runs.
type infoRunner struct {
	*fakeRunner
	info compat.Info
	err  error
}

func (r infoRunner) CLIInfo(context.Context) (compat.Info, error) { return r.info, r.err }

// A saved report has the builds, the window's state and its log, with what
// identifies people hidden.
func TestSaveFieldReport(t *testing.T) {
	dir := t.TempDir()
	saver := &fakeSaver{path: filepath.Join(dir, "report.txt")}
	r := infoRunner{fakeRunner: &fakeRunner{}, info: compat.Info{Build: "v9.9.9", Catalog: "c0ffee", Events: 3}}
	s := NewPotatoService(Dependencies{Runner: r, Reports: saver})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	run := s.State().Join.Run
	s.emitLog("join", run, "friend 0a1b2c3d4e connected via 198.51.100.4:41641")
	s.emitLog("host", 0, "invite potato://join/tcSecretSecretSecretSecret")
	r.joinEvent(forwarding)

	if err := s.SaveFieldReport(); err != nil {
		t.Fatal(err)
	}
	if len(saver.names) != 1 || !strings.HasPrefix(saver.names[0], "potato-report-") || !strings.HasSuffix(saver.names[0], ".txt") {
		t.Fatalf("suggested %q", saver.names)
	}
	b, err := os.ReadFile(saver.path)
	if err != nil {
		t.Fatal(err)
	}
	report := string(b)
	for _, want := range []string{
		"potato.exe: build v9.9.9, catalog c0ffee, events 3",
		"System: ",
		reportQuestions[0],
		fmt.Sprintf("Joining: ready #%d", run),
		"app factorio",
		"game: Factorio, not started",
		fmt.Sprintf("join #%d  friend [id] connected via [address]:41641", run),
		"potato://join/[hidden]",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
	for _, secret := range []string{"0a1b2c3d4e", "198.51.100.4", "Secret"} {
		if strings.Contains(report, secret) {
			t.Errorf("the report shows %q:\n%s", secret, report)
		}
	}
}

// Cancelling saves nothing; a failure says why without naming the file;
// the report keeps the latest lines.
func TestSaveFieldReportEdges(t *testing.T) {
	dir := t.TempDir()
	saver := &fakeSaver{}
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, Reports: saver})
	if err := s.SaveFieldReport(); err != nil {
		t.Fatalf("cancelled: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("cancelled, yet wrote %d files", len(entries))
	}

	saver.path = filepath.Join(dir, "missing", "report.txt")
	err := s.SaveFieldReport()
	if err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("unwritable: %v", err)
	}
	saver.path, saver.err = "", errors.New("no dialog")
	if err := s.SaveFieldReport(); err == nil {
		t.Fatal("a failed dialog saved")
	}

	for i := range reportLogSize + 5 {
		s.emitLog("ui", 0, fmt.Sprintf("entry %d", i))
	}
	report := s.fieldReport(time.Time{})
	if !strings.Contains(report, "potato.exe: not checked") {
		t.Errorf("header:\n%s", report)
	}
	if strings.Contains(report, "entry 4\n") || !strings.Contains(report, "entry 5\n") || !strings.Contains(report, fmt.Sprintf("entry %d\n", reportLogSize+4)) {
		t.Errorf("the report doesn't keep the latest %d lines", reportLogSize)
	}
}
