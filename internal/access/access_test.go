package access

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"tailscale.com/types/key"
)

func save(path string, b []byte) error { return os.WriteFile(path, b, 0o600) }

func TestApproveFlow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "friends.json")
	s, err := Load(path, false, save)
	if err != nil {
		t.Fatal(err)
	}
	var pending atomic.Int32
	s.OnPending = func(Entry) { pending.Add(1) }

	k := key.NewNode().Public()
	for range 3 { // clients retry about once a second
		if s.Allow(k) {
			t.Fatal("unknown client admitted")
		}
	}
	if n := pending.Load(); n != 1 {
		t.Fatalf("OnPending called %d times, want once", n)
	}

	if _, err := s.Approve(ID(k)[:4], "alice"); err != nil {
		t.Fatal(err)
	}
	if !s.Allow(k) {
		t.Fatal("approved client rejected")
	}

	// Approvals persist; pending entries don't.
	other := key.NewNode().Public()
	s.Allow(other)
	s2, err := Load(path, false, save)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.Allow(k) {
		t.Fatal("approval lost on reload")
	}
	if e, err := s2.Lookup("ALICE"); err != nil || e.Key != k {
		t.Fatalf("lookup by name: %v %v", e, err)
	}
	if _, err := s2.Lookup(ID(other)); err == nil {
		t.Fatal("pending client was persisted")
	}

	// Block (kick) sticks too.
	if _, err := s2.Block("alice"); err != nil {
		t.Fatal(err)
	}
	if s2.Allow(k) {
		t.Fatal("blocked client admitted")
	}
	s3, _ := Load(path, true, save) // even in open mode
	if s3.Allow(k) {
		t.Fatal("blocked client admitted after reload in open mode")
	}
}

func TestOpenMode(t *testing.T) {
	s, _ := Load("", true, nil)
	var seen atomic.Int32
	s.OnPending = func(Entry) { seen.Add(1) }
	k := key.NewNode().Public()
	if !s.Allow(k) || !s.Allow(k) {
		t.Fatal("open mode rejected a newcomer")
	}
	if seen.Load() != 1 {
		t.Fatalf("newcomer reported %d times, want once", seen.Load())
	}
	if _, err := s.Block(ID(k)); err != nil {
		t.Fatal(err)
	}
	if s.Allow(k) {
		t.Fatal("kicked client readmitted in open mode")
	}
}

func TestLookupAmbiguous(t *testing.T) {
	s, _ := Load("", false, nil)
	for range 40 {
		s.Allow(key.NewNode().Public())
	}
	// Single hex digits must collide among 40 keys.
	var ambiguous bool
	for _, p := range "0123456789abcdef" {
		if _, err := s.Lookup(string(p)); err != nil && strings.Contains(err.Error(), "matches") {
			ambiguous = true
		}
	}
	if !ambiguous {
		t.Fatal("expected an ambiguous prefix error")
	}
	if _, err := s.Lookup("zz"); err == nil {
		t.Fatal("lookup of unknown ID succeeded")
	}
	if _, err := s.Lookup(" "); err == nil {
		t.Fatal("empty lookup succeeded")
	}
}

func TestSaveFailureRollsBack(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "f.json"), false, func(string, []byte) error { return os.ErrPermission })
	k := key.NewNode().Public()
	s.Allow(k)
	if _, err := s.Approve(ID(k), ""); err == nil {
		t.Fatal("approve reported success despite save failure")
	}
	if s.Allow(k) {
		t.Fatal("unsaved approval took effect")
	}
}

func TestLoadRejectsMissingSave(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "f.json"), false, nil); err == nil {
		t.Fatal("Load with a path but no save func succeeded")
	}
}
