package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tailscale.com/tailcfg"
)

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "host-key.json")

	k1, err := loadOrCreateKeys(path, false)
	if err != nil {
		t.Fatal(err)
	}
	k1.Region = &tailcfg.DERPRegion{RegionID: 1, Nodes: []*tailcfg.DERPNode{{HostName: "derp.example.com"}}}
	if err := saveKeys(path, k1); err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateKeys(path, false)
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
	if _, err := loadOrCreateKeys(bad, false); err == nil {
		t.Fatal("accepted a key file with no psk")
	}

	k3, err := loadOrCreateKeys(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if k3.Node.Public() == k1.Node.Public() || k3.Region != nil {
		t.Fatal("-new did not produce a fresh identity")
	}
}

func TestKeyFileRecoversFromBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-key.json")
	k1, err := loadOrCreateKeys(path, false)
	if err != nil {
		t.Fatal(err)
	}
	// A second save keeps the first as .bak.
	if err := saveKeys(path, k1); err != nil {
		t.Fatal(err)
	}
	if _, err := readKeys(backupPath(path)); err != nil {
		t.Fatalf("no valid backup after save: %v", err)
	}

	if err := os.WriteFile(path, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateKeys(path, false)
	if err != nil {
		t.Fatalf("did not recover from backup: %v", err)
	}
	if k2.Node.Public() != k1.Node.Public() || k2.PSK != k1.PSK {
		t.Fatal("recovered a different identity")
	}
	if _, err := readKeys(path); err != nil {
		t.Fatalf("main key file not repaired: %v", err)
	}

	// Both damaged: a clear error, not a silent new identity.
	os.WriteFile(path, []byte("{garbage"), 0o600)
	os.WriteFile(backupPath(path), []byte("{garbage"), 0o600)
	if _, err := loadOrCreateKeys(path, false); err == nil {
		t.Fatal("replaced a damaged identity without -new")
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

func TestJoinPortsFor(t *testing.T) {
	inv := []uint16{7000}
	got, _ := joinPortsFor("6969", false, inv, true)
	if !slices.Equal(got, inv) {
		t.Errorf("invite ports not used: %v", got)
	}
	got, _ = joinPortsFor("6969", true, inv, true)
	if !slices.Equal(got, []uint16{6969}) {
		t.Errorf("explicit flag not honored: %v", got)
	}
	got, _ = joinPortsFor("6969", false, nil, false)
	if !slices.Equal(got, []uint16{6969}) {
		t.Errorf("default not used for portless invite: %v", got)
	}
	got, _ = joinPortsFor("25565", false, nil, true)
	if len(got) != 0 {
		t.Errorf("invite sharing no UDP should forward none, got %v", got)
	}
}
