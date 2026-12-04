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

// A default identity from before records keeps the ports it always
// shared, and once recorded, repeats them with the invite untagged, as
// before.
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

	// Another target isn't in the invite: it stays untagged.
	hs = start(t, shareOpts("", map[string]string{"target": "192.168.1.5", "tcp": "6969", "udp": "25565"}))
	hs.Release()
	hs = start(t, shareOpts("", nil))
	if hs.rec.Target.String() != "192.168.1.5" || hs.tag != "" {
		t.Fatalf("other target: %v tag %q", hs.rec.Target, hs.tag)
	}
	hs.Release()
}

// A saved share, or a -key-file identity, has no ports it always shared:
// without a record, it says what to share.
func TestNoServiceForSharesAndScripts(t *testing.T) {
	useConfigDir(t)
	_, err := prepareHost(shareOpts("brandnew", nil))
	wantCode(t, err, "no-service")
	o := shareOpts("brandnew", nil)
	o.mode = keysNew
	_, err = prepareHost(o)
	wantCode(t, err, "no-service")
	if _, err := os.Stat(filepath.Join(shareDir("brandnew"), "host-key.json")); !os.IsNotExist(err) {
		t.Fatal("a refused share start made an identity")
	}
	start(t, shareOpts("brandnew", map[string]string{"tcp": "7777"})).Release()
	if hs := start(t, shareOpts("brandnew", nil)); hs.rec.portList() != "tcp 7777" {
		t.Fatalf("share restart: %q", hs.rec.portList())
	} else {
		hs.Release()
	}

	// A scripted identity keeps no record, so even an existing one is asked.
	kf := filepath.Join(t.TempDir(), "k.json")
	start(t, shareOpts("", map[string]string{"key-file": kf, "tcp": "7777"})).Release()
	_, err = prepareHost(shareOpts("", map[string]string{"key-file": kf}))
	wantCode(t, err, "no-service")
}

// A default identity left only in its backup is listed, so the companion
// doesn't take it for one that was never made.
func TestBackupOnlyIdentityIsListed(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	if err := os.Remove(defaultKeyFile()); err != nil {
		t.Fatal(err)
	}
	infos, err := listShares()
	if err != nil || len(infos) != 1 || !infos[0].Default {
		t.Fatalf("listing: %+v, %v", infos, err)
	}
}
