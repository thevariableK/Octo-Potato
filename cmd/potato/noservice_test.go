package main

import (
	"os"
	"path/filepath"
	"testing"
)

// potato serves any app, so a start that doesn't say what to share
// doesn't guess for an identity that has never shared anything; one that
// has keeps sharing it.
func TestNoImplicitService(t *testing.T) {
	useConfigDir(t)
	rec := filepath.Join(configDir(), "share.json")

	// A new default identity, a new -key-file one, or one with only a
	// target: asked, and nothing is made.
	for name, flags := range map[string]map[string]string{
		"plain":         nil,
		"target only":   {"target": "127.0.0.1"},
		"new key file":  {"key-file": filepath.Join(t.TempDir(), "k.json")},
		"no key at all": {"key-file": ""},
	} {
		_, err := prepareHost(shareOpts("", flags))
		wantCode(t, err, "no-service")
		if t.Failed() {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(defaultKeyFile()); !os.IsNotExist(err) {
		t.Fatal("a refused start made the default identity")
	}
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Fatal("a refused start wrote a record")
	}

	// Ports given: shared, tagged custom, and recorded.
	hs := start(t, shareOpts("", map[string]string{"tcp": "7777", "udp": ""}))
	hs.Release()
	// From then on, plain `potato host` shares what it shared last.
	hs = start(t, shareOpts("", nil))
	if hs.rec.portList() != "tcp 7777" || hs.tag != "custom" || hs.fikaDefaults {
		t.Fatalf("plain restart: %q tag %q fikaDefaults %v", hs.rec.portList(), hs.tag, hs.fikaDefaults)
	}
	hs.Release()
	// Flags still say it all for the default identity.
	hs = start(t, shareOpts("", map[string]string{"udp": "9000"}))
	if hs.rec.portList() != "udp 9000" {
		t.Fatalf("-udp: %q", hs.rec.portList())
	}
	hs.Release()

	// -new makes a new identity for what the record says.
	o := shareOpts("", nil)
	o.mode = keysNew
	hs = start(t, o)
	if hs.rec.portList() != "udp 9000" || hs.tag != "custom" {
		t.Fatalf("-new: %q tag %q", hs.rec.portList(), hs.tag)
	}
	hs.Release()

	// Without a record, -new is a new identity like any other: asked.
	os.Remove(rec)
	_, err := prepareHost(o)
	wantCode(t, err, "no-service")
}

// An identity from before records keeps the ports it always shared, and
// once recorded, repeats them with the invite untagged, as before.
func TestOldIdentityKeepsItsPorts(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("", nil))
	if hs.rec.portList() != "tcp 6969, udp 25565" || hs.tag != "" || !hs.fikaDefaults {
		t.Fatalf("first start: %q tag %q fikaDefaults %v", hs.rec.portList(), hs.tag, hs.fikaDefaults)
	}
	hs.Release()
	hs = start(t, shareOpts("", nil))
	if hs.rec.portList() != "tcp 6969, udp 25565" || hs.tag != "" {
		t.Fatalf("recorded: %q tag %q", hs.rec.portList(), hs.tag)
	}
	hs.Release()

	// A scripted identity from before (a key file of its own) too.
	kf := filepath.Join(t.TempDir(), "k.json")
	if _, err := loadOrCreateKeys(kf, keysLoad); err != nil {
		t.Fatal(err)
	}
	hs = start(t, shareOpts("", map[string]string{"key-file": kf}))
	if hs.rec.portList() != "tcp 6969, udp 25565" || !hs.fikaDefaults {
		t.Fatalf("scripted: %q fikaDefaults %v", hs.rec.portList(), hs.fikaDefaults)
	}
	hs.Release()
}
