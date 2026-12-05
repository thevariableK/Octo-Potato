package main

import (
	"io/fs"
	"strings"
	"testing"
)

func TestEmbeddedAssets(t *testing.T) {
	for _, name := range []string{"assets/index.html", "assets/app.js", "assets/styles.css"} {
		if _, err := fs.Stat(uiAssets, name); err != nil {
			t.Fatalf("embedded asset %s: %v", name, err)
		}
	}
	index, err := fs.ReadFile(uiAssets, "assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"ditherfield", "ember", "dark", "retro95"} {
		if !strings.Contains(string(index), theme) {
			t.Errorf("index.html does not reference theme %q", theme)
		}
	}
	app, err := fs.ReadFile(uiAssets, "assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"StartHost", "StopHost", "StartJoin", "StopJoin", "SetTheme", "RegisterProtocol", "UnregisterProtocol", "CopyText", "State", "SendHostCommand", "ApproveFriend", "DenyFriend", "PreviewInvite",
		"KeepAccessAndStart", "StartAdoptedShare", "DismissRefusal", "RetryJoin", "DismissJoinRefusal",
		"RefreshShares", "SelectShare", "CreateShare", "CreateCustomShare", "RemoveShare", "AdoptShare", "ResumeAdoption",
		"CheckLauncher", "RemoveLauncherServers"} {
		if !strings.Contains(string(app), "main.PotatoService."+method) {
			t.Errorf("app.js does not call %s", method)
		}
	}
}

// The page keeps its guards: a content security policy that runs only the
// window's own files, and drops refused outside the invite box.
func TestAssetGuards(t *testing.T) {
	index, err := fs.ReadFile(uiAssets, "assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`http-equiv="Content-Security-Policy"`, "default-src 'self'", "script-src 'self'", "object-src 'none'", "frame-src 'none'"} {
		if !strings.Contains(string(index), want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	if strings.Contains(string(index), "<script>") || strings.Contains(string(index), " onclick=") {
		t.Error("index.html has inline script, which the policy refuses")
	}
	app, err := fs.ReadFile(uiAssets, "assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"['dragover', 'drop']", "event.preventDefault();", "'inviteInput'"} {
		if !strings.Contains(string(app), want) {
			t.Errorf("app.js lacks the drop guard (%q)", want)
		}
	}
}
