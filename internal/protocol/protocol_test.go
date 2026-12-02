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
