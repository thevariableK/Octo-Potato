package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAddReplacesStaleEntriesForSameAddress(t *testing.T) {
	p := writeFixture(t, fixture)
	hostA := Server{Name: "potato: friend aaa", IpAddress: "127.0.0.1:6969", ServerId: "potato-aaa"}
	hostB := Server{Name: "potato: friend bbb", IpAddress: "127.0.0.1:6969", ServerId: "potato-bbb"}
	other := Server{Name: "potato: friend ccc", IpAddress: "127.0.0.2:6969", ServerId: "potato-ccc"}
	Add(p, hostA, false)
	Add(p, other, false)
	ch, err := Add(p, hostB, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Removed) != 1 || ch.Removed[0] != "potato-aaa" {
		t.Fatalf("removed %v, want the stale entry for the same address", ch.Removed)
	}
	ids := map[string]bool{}
	for _, s := range servers(t, p) {
		ids[s.ServerId] = true
	}
	if ids["potato-aaa"] || !ids["potato-bbb"] || !ids["potato-ccc"] || !ids["1764460000"] {
		t.Fatalf("servers = %v", ids)
	}
}

func TestAddKeepsUserEditsToOurEntry(t *testing.T) {
	p := writeFixture(t, `{"Servers": [{"Name": "Bob's raid night", "IpAddress": "127.0.0.1:6969", "ServerId": "potato-abc", "Extra": [1, 2]}]}`)
	moved := Server{Name: "potato: friend abc", IpAddress: "127.0.0.2:7000", ServerId: "potato-abc"}
	ch, err := Add(p, moved, false)
	if err != nil || len(ch.Updated) != 1 {
		t.Fatalf("%+v, %v", ch, err)
	}
	var v struct{ Servers []map[string]any }
	b, _ := os.ReadFile(p)
	json.Unmarshal(b, &v)
	e := v.Servers[0]
	if e["Name"] != "Bob's raid night" || e["IpAddress"] != "127.0.0.2:7000" || e["Extra"] == nil {
		t.Fatalf("entry = %v; want the user's name and extra field kept, address updated", e)
	}
}

func TestConcurrentAddsKeepBoth(t *testing.T) {
	p := writeFixture(t, fixture)
	errs := make(chan error, 2)
	for _, id := range []string{"potato-one", "potato-two"} {
		go func() {
			_, err := Add(p, Server{Name: id, IpAddress: id + ":1", ServerId: id}, false)
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]bool{}
	for _, s := range servers(t, p) {
		ids[s.ServerId] = true
	}
	if !ids["potato-one"] || !ids["potato-two"] {
		t.Fatalf("a concurrent add was lost: %v", ids)
	}
	if _, err := os.Stat(p + ".potato-lock"); !os.IsNotExist(err) {
		t.Error("lock file left behind")
	}
}

func TestStaleLockIsBroken(t *testing.T) {
	p := writeFixture(t, fixture)
	lock := p + ".potato-lock"
	os.WriteFile(lock, nil, 0o600)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(lock, old, old)
	if _, err := Add(p, ours, false); err != nil {
		t.Fatalf("stale lock blocked the edit: %v", err)
	}
}

// An unremovable stale lock (e.g. a directory or locked handle) must time
// out at lockWait instead of busy-spinning forever.
func TestUnremovableStaleLockRespectsDeadline(t *testing.T) {
	p := writeFixture(t, fixture)
	lock := p + ".potato-lock"
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	// Put a child file inside so os.Remove(lock) fails on all platforms.
	if err := os.WriteFile(filepath.Join(lock, "busy"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(lock, old, old)

	prev := lockWait
	lockWait = 150 * time.Millisecond
	t.Cleanup(func() { lockWait = prev })

	start := time.Now()
	_, err := Add(p, ours, false)
	if err == nil {
		t.Fatal("Add succeeded despite unremovable lock")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Add took %v; expected timeout near %v", time.Since(start), lockWait)
	}
}
