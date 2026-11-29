package main

import (
	"os"
	"path/filepath"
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

	k3, err := loadOrCreateKeys(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if k3.Node.Public() == k1.Node.Public() || k3.Region != nil {
		t.Fatal("-new did not produce a fresh identity")
	}

	if err := os.WriteFile(path, []byte(`{"node":"`+mustText(t, k1)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeys(path, false); err == nil {
		t.Fatal("accepted a key file with no psk")
	}
}

func mustText(t *testing.T, k hostKeys) string {
	b, err := k.Node.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParsePorts(t *testing.T) {
	got, err := parsePorts(" 6969, 25565 ,")
	if err != nil || len(got) != 2 || got[0] != 6969 || got[1] != 25565 {
		t.Fatalf("parsePorts = %v, %v", got, err)
	}
	for _, bad := range []string{"0", "70000", "abc"} {
		if _, err := parsePorts(bad); err == nil {
			t.Errorf("parsePorts(%q) succeeded", bad)
		}
	}
	if got, err := parsePorts(""); err != nil || len(got) != 0 {
		t.Errorf(`parsePorts("") = %v, %v`, got, err)
	}
}
