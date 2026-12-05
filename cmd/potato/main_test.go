package main

import (
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/tailcfg"
)

func TestUsageDocumentsCurrentInterface(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	usage()
	w.Close()
	os.Stderr = old
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{
		"[-backend port]",
		"[-copy=false]",
		"potato link <potato://invite>",
		"confirm a clicked invite",
		"potato join -udp-stats",
		"detailed field-test logging",
		"[-share name]",
		"[-keep-guests[=digest]]",
		"potato shares",
		"potato share remove [-confirm name] <name>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("usage missing %q:\n%s", want, text)
		}
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "host-key.json")

	k1, err := loadOrCreateKeys(path, keysLoad)
	if err != nil {
		t.Fatal(err)
	}
	k1.Region = &tailcfg.DERPRegion{RegionID: 1, Nodes: []*tailcfg.DERPNode{{HostName: "derp.example.com"}}}
	if err := saveKeys(path, k1); err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateKeys(path, keysLoad)
	if err != nil {
		t.Fatal(err)
	}
	if k2.Node.Public() != k1.Node.Public() || k2.PSK != k1.PSK ||
		k2.Region == nil || k2.Region.Nodes[0].HostName != "derp.example.com" {
		t.Fatal("reloaded keys differ; invite would change across restarts")
	}

	// A file with a missing psk is rejected, not silently regenerated.
	nodeText, err := k1.Node.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"node":"`+string(nodeText)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeys(bad, keysLoad); err == nil {
		t.Fatal("accepted a key file with no psk")
	}

	k3, err := loadOrCreateKeys(path, keysNew)
	if err != nil {
		t.Fatal(err)
	}
	if k3.Node.Public() == k1.Node.Public() || k3.Region != nil {
		t.Fatal("-new did not produce a fresh identity")
	}
}

func TestKeyFileRecoversFromBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-key.json")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	k1, err := loadOrCreateKeys(path, keysLoad)
	if err != nil {
		t.Fatal(err)
	}
	// Pinning the region (the second save in runHost) must reach the
	// backup too, or a restore would change the invite.
	k1.Region = &tailcfg.DERPRegion{RegionID: 1, Nodes: []*tailcfg.DERPNode{{HostName: "derp.example.com"}}}
	if err := saveKeys(path, k1); err != nil {
		t.Fatal(err)
	}
	if bk, err := readKeys(backupPath(path)); err != nil || bk.Region == nil {
		t.Fatalf("backup missing or without pinned region: %+v, %v", bk.Region, err)
	}

	write(path, "{garbage")
	k2, err := loadOrCreateKeys(path, keysLoad)
	if err != nil {
		t.Fatalf("did not recover from backup: %v", err)
	}
	if k2.Node.Public() != k1.Node.Public() || k2.PSK != k1.PSK || k2.Region == nil {
		t.Fatal("recovered a different identity or lost the pinned region")
	}
	if _, err := readKeys(path); err != nil {
		t.Fatalf("main key file not repaired: %v", err)
	}

	// Both damaged: a clear error, not a silent new identity.
	write(path, "{garbage")
	write(backupPath(path), "{garbage")
	if _, err := loadOrCreateKeys(path, keysLoad); err == nil {
		t.Fatal("replaced a damaged identity without -new")
	}
}

func TestKeyFileIOErrorNotTreatedAsDamage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "host-key.json")
	// A directory where the file should be makes ReadFile fail with an
	// I/O error rather than not-found or bad contents.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	bak := `{"sentinel": true}`
	if err := os.WriteFile(backupPath(path), []byte(bak), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeys(path, keysLoad); err == nil {
		t.Fatal("I/O error was not reported")
	}
	if b, _ := os.ReadFile(backupPath(path)); string(b) != bak {
		t.Fatal("backup was modified after an I/O error")
	}
}

func TestCheckBind(t *testing.T) {
	for _, tc := range []struct {
		addr   string
		expose bool
		ok     bool
	}{
		{"127.0.0.1", false, true},
		{"127.77.0.3", false, true},
		{"::1", false, true},
		{"0.0.0.0", false, false},
		{"0.0.0.0", true, true},
		{"192.168.1.5", false, false},
		{"224.0.0.1", true, false},
	} {
		err := checkBind(netip.MustParseAddr(tc.addr), tc.expose)
		if (err == nil) != tc.ok {
			t.Errorf("checkBind(%s, expose=%v) = %v, want ok=%v", tc.addr, tc.expose, err, tc.ok)
		}
	}
}

func TestCheckTarget(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1": true, "192.168.1.20": true, "0.0.0.0": false, "::": false, "239.1.1.1": false,
	} {
		if err := checkTarget(netip.MustParseAddr(addr)); (err == nil) != ok {
			t.Errorf("checkTarget(%s) = %v, want ok=%v", addr, err, ok)
		}
	}
}

func TestJoinDoubleDashAndNoInviteLeakInFlagError(t *testing.T) {
	// "--" terminates flags, so a dash-prefixed chat invite must reach
	// invite.Parse (failing with invite-invalid here) instead of the
	// misplaced-flag error.
	err := runJoinIO(t.Context(), []string{"-key-file", "", "--", "- potato://join/not-an-invite"}, strings.NewReader(""), io.Discard, io.Discard)
	if errorCode(err) != "invite-invalid" {
		t.Fatalf("join after --: err = %v (code %q), want invite-invalid", err, errorCode(err))
	}
	// Without "--", a real flag after the invite is still rejected.
	err = runJoinIO(t.Context(), []string{"-key-file", "", "potato://join/not-an-invite", "-tcp", "6969"}, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "before the invite") {
		t.Fatalf("misplaced flag: err = %v", err)
	}
	// A dash-prefixed token after positional chat text containing an invite
	// must never echo the invite in the misplaced-flag error.
	secret := "-potato://join/tcSECRETTOKEN1234567890"
	err = runJoinIO(t.Context(), []string{"-key-file", "", "hey", secret}, strings.NewReader(""), io.Discard, io.Discard)
	if err != nil && strings.Contains(err.Error(), "tcSECRETTOKEN") {
		t.Fatalf("error echoed private invite: %v", err)
	}
}
