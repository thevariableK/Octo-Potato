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
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

func TestRedactReport(t *testing.T) {
	names := []string{"Desktop-7QX", "kestrel", "al", "", "Иван", "Zoë"}
	// Home folders, spelled so that this file holds none.
	win, linux, mac := `C:\`+"Users"+`\`, "/"+"home/", "/"+"Users/"
	digest := strings.Repeat("3f9a", 16)
	for _, c := range []struct{ in, want string }{
		{"join potato://join/tcABCDEF?app=factorio now", "join potato://join/[hidden] now"},
		{"connecting to tcAbCdEfGhIjKlMnOpQrStUvWx_-12", "connecting to tc[hidden]"},
		{"approved 0a1b2c3d4e (Alice), digest " + digest, "approved [id] (Alice), digest [id]"},
		// Counts aren't digests.
		{"rx 12345678901 tx 23456789012", "rx 12345678901 tx 23456789012"},
		{"saved " + win + `kestrel\AppData\x.json`, "saved " + win + `[user]\AppData\x.json`},
		// A folder name may have spaces and apostrophes: all of it goes,
		// up to the next separator or a closing quote.
		{`saved c:/users/Someone Else/x`, `saved c:/users/[user]/x`},
		{"saved " + win + `O'Brien\AppData`, "saved " + win + `[user]\AppData`},
		{`"` + win + `sam" and '` + win + `robin', ok`, `"` + win + `[user]" and '` + win + `[user]', ok`},
		{"read " + linux + "robin/.config and " + mac + "sam/Library", "read " + linux + "[user]/.config and " + mac + "[user]/Library"},
		{`copied from \\NAS-01\games\x`, `copied from \\[host]\games\x`},
		{"direct path via 203.0.113.7:41641", "direct path via [address]:41641"},
		{"forwarding 127.0.0.1:34197 and 0.0.0.0:7777", "forwarding 127.0.0.1:34197 and 0.0.0.0:7777"},
		{"via [2001:db8::17]:41641 and fe80::1%eth0", "via [address]:41641 and [address]"},
		{"2001:db8::17: connection refused", "[address]: connection refused"},
		{"fe80::1: permission denied and peer:2001:db8::17", "[address]: permission denied and peer:[address]"},
		{"2001:db8::: error", "[address]: error"},
		// A list of addresses, as Go prints a slice, and a zone with a
		// space: the lone brackets stay, the addresses don't.
		{"local addrs [2001:db8::1 2001:db8::2]", "local addrs [[address] [address]]"},
		{"prefixes [fd7a:115c:a1e0::1234/128 100.64.0.1/32]", "prefixes [[address]/128 [address]/32]"},
		{"zone [fe80::1%Ethernet 2]:443", "zone [[address] 2]:443"},
		{"mapped [::ffff:192.0.2.5]:41641 and 64:ff9b::198.51.100.4", "mapped [::ffff:[address]]:41641 and [address][address]"},
		{"next to text: x203.0.113.7_1", "next to text: x[address]_1"},
		{"local [::1]:80 at 15:04:05", "local [::1]:80 at 15:04:05"},
		{"on DESKTOP-7qx, KESTREL's game; also alpha", "on [name], [name]'s game; also alpha"},
		{`D:\Иван\SPT, иван again, not Ивановка; Zoë's too`, `D:\[name]\SPT, [name] again, not Ивановка; [name]'s too`},
		{"build v1.2.3 caught up", "build v1.2.3 caught up"},
		// A CI build names its commit; anything else after "ci-" may be an ID.
		{"potato " + ciBuild, "potato " + ciBuild},
		{"ci-0a1b2c3d4e and xci-0a1b2c3d4e", "ci-[id] and xci-[id]"},
		{"ci-" + strings.Repeat("ab", 32) + " and ci-12345678901", "ci-[id] and ci-12345678901"},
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

// useReportNames makes names this machine's, for the test.
func useReportNames(t *testing.T, names ...string) {
	old := reportNames
	reportNames = func() []string { return names }
	t.Cleanup(func() { reportNames = old })
}

// A saved report has the builds, the window's state and its log, with what
// identifies people hidden, but not the window's own labels.
// ciBuild is how CI stamps a build: its commit's full hash.
var ciBuild = "ci-" + strings.Repeat("3f9a", 10)

func TestSaveFieldReport(t *testing.T) {
	useReportNames(t, "kestrel", "host")
	dir := t.TempDir()
	saver := &fakeSaver{path: filepath.Join(dir, "report.txt")}
	r := infoRunner{fakeRunner: &fakeRunner{}, info: compat.Info{Build: ciBuild, Catalog: "a1b2c3d4e5f6", Events: 3}}
	s := NewPotatoService(Dependencies{Runner: r, Reports: saver})
	if err := s.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	run := s.State().Join.Run
	s.emitLog("join", run, "friend 0a1b2c3d4e connected via 198.51.100.4:41641")
	s.emitLog("join", run, "10:32:32 potato "+ciBuild)
	s.emitLog("host", 0, "invite potato://join/tcSecretSecretSecretSecret for KESTREL's host")
	s.RememberLog("join", "couldn't stop: no join")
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
		// A CI build's commit and the catalog revision look like IDs, but
		// they are what the report is for.
		"potato.exe: build " + ciBuild + ", catalog a1b2c3d4e5f6, events 3",
		"System: ",
		reportQuestions[0],
		"Hosting: idle",
		fmt.Sprintf("Joining: ready #%d", run),
		"app factorio",
		"game: Factorio, not launched by potato",
		fmt.Sprintf("join #%d  friend [id] connected via [address]:41641", run),
		// potato's own local time goes; the report's UTC time stays.
		fmt.Sprintf("join #%d  potato %s\n", run, ciBuild),
		"host     invite potato://join/[hidden] for [name]'s [name]",
		"join     couldn't stop: no join",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
	for _, secret := range []string{"0a1b2c3d4e", "198.51.100.4", "Secret", "KESTREL"} {
		if strings.Contains(report, secret) {
			t.Errorf("the report shows %q:\n%s", secret, report)
		}
	}
}

// Cancelling saves nothing; failures say why without naming the file;
// potato.exe that can't be checked says so, redacted; the report keeps
// the latest lines; lines from the page are bounded.
func TestSaveFieldReportEdges(t *testing.T) {
	useReportNames(t)
	dir := t.TempDir()
	saver := &fakeSaver{}
	r := infoRunner{fakeRunner: &fakeRunner{}, err: errors.New("no answer from 198.51.100.9")}
	s := NewPotatoService(Dependencies{Runner: r, Reports: saver})
	saved := func() bool {
		s.reportMu.Lock()
		defer s.reportMu.Unlock()
		for _, l := range s.reportLog {
			if strings.Contains(l.text, "saved a field-test report") {
				return true
			}
		}
		return false
	}
	if err := s.SaveFieldReport(); err != nil || len(saver.names) != 1 || saved() {
		t.Fatalf("cancelled: %v, asked %d, saved %v", err, len(saver.names), saved())
	}

	saver.path = filepath.Join(dir, "missing", "report.txt")
	err := s.SaveFieldReport()
	if err == nil || strings.Contains(err.Error(), dir) || saved() {
		t.Fatalf("unwritable: %v", err)
	}
	saver.path, saver.err = "", errors.New("no dialog")
	if err := s.SaveFieldReport(); err == nil {
		t.Fatal("a failed dialog saved")
	}

	s.RememberLog("<b>", strings.Repeat("x", 2*maxWindowLine))
	for i := range reportLogSize + 5 {
		s.emitLog("ui", 0, fmt.Sprintf("entry %d", i))
	}
	report := s.fieldReport(time.Time{})
	if !strings.Contains(report, "potato.exe: couldn't check: no answer from [address]") {
		t.Errorf("header:\n%s", report)
	}
	if strings.Contains(report, "entry 4\n") || !strings.Contains(report, "entry 5\n") || !strings.Contains(report, fmt.Sprintf("entry %d\n", reportLogSize+4)) {
		t.Errorf("the report doesn't keep the latest %d lines", reportLogSize)
	}

	s = NewPotatoService(Dependencies{Runner: &fakeRunner{}})
	s.RememberLog("<b>", strings.Repeat("x", 2*maxWindowLine))
	if l := s.reportLog[0]; l.scope != "ui" || len(l.text) != maxWindowLine {
		t.Errorf("page line: scope %q, %d bytes", l.scope, len(l.text))
	}
	if err := s.SaveFieldReport(); err == nil {
		t.Error("saved without a way to ask where")
	}

	// A bad invite after a previous join must not report the earlier join's app.
	r2 := &fakeRunner{}
	s2 := NewPotatoService(Dependencies{Runner: r2})
	if err := s2.StartJoin(appLink(t, "factorio", nil, []uint16{34197})); err != nil {
		t.Fatal(err)
	}
	r2.joinEvent(&stream.Stopped{Type: stream.TypeStopped})
	r2.joinProc.waitCh <- nil
	waitFor(t, "join idle", func() bool { return s2.State().Join.Phase == PhaseIdle })
	_ = s2.StartJoin("not-an-invite")
	if rep := s2.fieldReport(time.Time{}); strings.Contains(rep, "app factorio") {
		t.Errorf("bad invite carried over previous join's app:\n%s", rep)
	}
}
