package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Lines in the window hide the user names in home folders and the
// machines in network paths, and so do errors the page logs.
func TestWindowHidesHomes(t *testing.T) {
	home := `C:\` + "Users" + `\someone else\AppData\potato\friends.json`
	var logged []LogEntry
	s := NewPotatoService(Dependencies{Runner: &fakeRunner{}, EmitLog: func(e LogEntry) { logged = append(logged, e) }})
	s.emitLog("host", 1, "warning: open "+home+": access denied")
	if len(logged) != 1 || strings.Contains(logged[0].Message, "someone") || !strings.Contains(logged[0].Message, `[user]\AppData`) {
		t.Fatalf("logged %+v", logged)
	}
	got := s.RememberLog("host", `couldn't save `+home+` or \\`+`fileserver\share\x`)
	if strings.Contains(got, "someone") || strings.Contains(got, "fileserver") {
		t.Fatalf("RememberLog showed %q", got)
	}
	for _, l := range s.reportLog {
		if strings.Contains(l.text, "someone") || strings.Contains(l.text, "fileserver") {
			t.Fatalf("kept %q", l.text)
		}
	}
	long := "a" + strings.Repeat("é", maxWindowLine)
	if got := s.RememberLog("ui", long); got != long {
		t.Fatal("the page doesn't get the whole line to show")
	}
	if kept := s.reportLog[len(s.reportLog)-1].text; !utf8Valid(kept) || len(kept) > maxWindowLine {
		t.Fatalf("kept %d bytes, valid UTF-8 %v", len(kept), utf8Valid(kept))
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

// potato runs in its own folder, not wherever the window was started.
func TestCLICommandFolder(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "potato.exe")
	if cmd := cliCommand(context.Background(), exe, "version"); cmd.Dir != filepath.Dir(exe) {
		t.Fatalf("Dir = %q, want %q", cmd.Dir, filepath.Dir(exe))
	}
	if cmd := cliCommand(context.Background(), "potato.exe"); cmd.Dir != "" || cmd.Err == nil {
		t.Fatalf("a bare name: Dir %q, Err %v; want it refused", cmd.Dir, cmd.Err)
	}
}
