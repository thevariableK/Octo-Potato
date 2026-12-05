package protocol

import (
	"runtime"
	"testing"
)

func TestCommandLineQuotesExecutable(t *testing.T) {
	got := CommandLine(`C:\Potato Tools\A User\potato-ui.exe`)
	want := `"C:\Potato Tools\A User\potato-ui.exe" "%1"`
	if got != want {
		t.Fatalf("CommandLine = %q, want %q", got, want)
	}
}

func TestHandlerCommands(t *testing.T) {
	cli := Handler{Exe: `C:\Program Files\potato\potato.exe`, Verb: "link"}.Command()
	if want := `"C:\Program Files\potato\potato.exe" link "%1"`; cli != want {
		t.Fatalf("CLI command = %q, want %q", cli, want)
	}
	ui := CommandLine(`D:\Games\Potato-UI.exe`)
	for _, c := range []struct {
		command        string
		cli, companion bool
	}{
		{cli, true, false},
		{ui, false, true},
		{`"C:\Other\other.exe" "%1"`, false, false},
		{`"C:\notpotato.exe" link "%1"`, false, false},
		{`"C:\Tools\wrapper.exe" "C:\Games\potato.exe" link "%1"`, false, false},
		{`cmd.exe /c "C:\potato.exe" link "%1"`, false, false},
		{`"C:\Tools\wrapper.exe" "C:\Games\potato-ui.exe" "%1"`, false, false},
		{"", false, false},
	} {
		if got := IsCLICommand(c.command); got != c.cli {
			t.Errorf("IsCLICommand(%q) = %v", c.command, got)
		}
		if got := IsCompanionCommand(c.command); got != c.companion {
			t.Errorf("IsCompanionCommand(%q) = %v", c.command, got)
		}
	}
	for _, h := range []Handler{{}, {Exe: `C:\a"b\potato.exe`}, {Exe: `C:\potato.exe`, Verb: `x" "y`}} {
		if err := h.validate(); err == nil {
			t.Errorf("handler %+v accepted", h)
		}
	}
}

func TestValidHandlerPath(t *testing.T) {
	for _, p := range []string{ClassesPath("potato"), `Software\potato-test-1`} {
		if err := validHandlerPath(p); err != nil {
			t.Errorf("validHandlerPath(%q) = %v", p, err)
		}
	}
	for _, p := range []string{"", "Software", `Software\`, `\Software\x`, `Software\\x`, `Software\ \x`} {
		if err := validHandlerPath(p); err == nil {
			t.Errorf("validHandlerPath(%q) accepted", p)
		}
	}
}

func TestInviteFromArgs(t *testing.T) {
	args := []string{`C:\potato-ui.exe`, "potato://join/tcABC_def-123"}
	if got := InviteFromArgs(args, "potato"); got != "potato://join/tcABC_def-123" {
		t.Fatalf("InviteFromArgs = %q", got)
	}
	if got := InviteFromArgs([]string{`"potato://join/tcABC"`}, "potato"); got != "potato://join/tcABC" {
		t.Fatalf("InviteFromArgs quoted = %q", got)
	}
	if got := InviteFromArgs([]string{"https://example.com", "potato-ui.exe"}, "potato"); got != "" {
		t.Fatalf("InviteFromArgs absent = %q", got)
	}
}

func TestUnsupportedPlatformBehavior(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows-specific behavior covered by protocol_windows_test.go")
	}
	if err := Register("potato-test", `C:\potato-ui.exe`); err == nil {
		t.Fatal("Register succeeded on unsupported platform")
	}
	if _, err := Registered("potato-test", `C:\potato-ui.exe`); err == nil {
		t.Fatal("Registered succeeded on unsupported platform")
	}
	if err := Unregister("potato-test", `C:\potato-ui.exe`); err == nil {
		t.Fatal("Unregister succeeded on unsupported platform")
	}
}
