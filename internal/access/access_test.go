package access

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

	// Someone new is let in only by their whole ID.
	if _, err := s.Approve(ID(k)[:4], "alice"); err == nil {
		t.Fatal("a shortened ID approved someone new")
	}
	if _, err := s.Approve(strings.ToUpper(ID(k)), "alice"); err != nil {
		t.Fatal(err)
	}
	if !s.Allow(k) {
		t.Fatal("approved client rejected")
	}
	// Once known, a shortened ID or the name finds them.
	if _, err := s.Block(ID(k)[:4]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve("alice", ""); err != nil {
		t.Fatal(err)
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
	if !s.Blocked(k) {
		t.Fatal("kicked client isn't blocked")
	}
	other := key.NewNode().Public()
	if s.Allow(other); s.Blocked(other) {
		t.Fatal("an -open guest is blocked")
	}
	if s.Blocked(key.NewNode().Public()) {
		t.Fatal("someone unlisted is blocked")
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

func TestNameRules(t *testing.T) {
	s, _ := Load("", false, nil)
	a, b := key.NewNode().Public(), key.NewNode().Public()
	s.Allow(a)
	s.Allow(b)
	if _, err := s.Approve(ID(a), "Bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(ID(b), "bob"); err == nil {
		t.Fatal("duplicate name (different case) accepted")
	}
	if _, err := s.Approve(ID(b), "be8"); err == nil {
		t.Fatal("hex-looking name accepted; it would shadow ID prefixes")
	}
	if _, err := s.Approve(ID(a), "Bob"); err != nil {
		t.Fatalf("re-approving with its own name: %v", err)
	}
	if e, err := s.Lookup("BOB"); err != nil || e.Key != a {
		t.Fatalf("name lookup: %v %v", e, err)
	}
}

func TestBlockSurvivesSaveFailure(t *testing.T) {
	var fail atomic.Bool
	s, _ := Load(filepath.Join(t.TempDir(), "f.json"), false, func(p string, b []byte) error {
		if fail.Load() {
			return os.ErrPermission
		}
		return os.WriteFile(p, b, 0o600)
	})
	k := key.NewNode().Public()
	s.Allow(k)
	if _, err := s.Approve(ID(k), ""); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	e, err := s.Block(ID(k))
	if !errors.Is(err, ErrNotSaved) {
		t.Fatalf("Block err = %v, want ErrNotSaved", err)
	}
	if e.Key != k {
		t.Fatal("Block didn't return the entry on save failure")
	}
	if s.Allow(k) {
		t.Fatal("block was rolled back after a save failure; kick failed open")
	}
}

func TestOpenModeListAndSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.json")
	s, _ := Load(path, true, save)
	visitor, friend := key.NewNode().Public(), key.NewNode().Public()
	s.Allow(visitor)
	s.Allow(friend)
	if _, err := s.Approve(ID(friend), "pal"); err != nil {
		t.Fatal(err)
	}
	for _, e := range s.List() {
		if e.Status != Allowed {
			t.Errorf("%s listed as %v in open mode, want allowed", e.Label(), e.Status)
		}
		if (e.Key == visitor) != e.Transient {
			t.Errorf("%s transient = %v", e.Label(), e.Transient)
		}
	}
	// Only the explicit approval is saved.
	s2, _ := Load(path, false, save)
	if !s2.Allow(friend) || s2.Allow(visitor) {
		t.Fatal("open-mode visitor was persisted, or approval lost")
	}
}

func TestPendingFloodBounded(t *testing.T) {
	s, _ := Load("", false, nil)
	clock := time.Unix(1000, 0)
	s.now = func() time.Time { return clock }
	var announced atomic.Int32
	s.OnPending = func(Entry) { announced.Add(1) }
	friend := key.NewNode().Public()
	s.Allow(friend)
	s.Approve(ID(friend), "pal")

	for range 500 {
		clock = clock.Add(time.Millisecond)
		s.Allow(key.NewNode().Public())
	}
	if n := len(s.List()); n > MaxPending+1 {
		t.Fatalf("%d entries after a flood, want at most %d", n, MaxPending+1)
	}
	if _, err := s.Lookup("pal"); err != nil {
		t.Fatal("flood evicted an approved friend")
	}
	if n := announced.Load(); n > notifyBurst+1 {
		t.Fatalf("%d announcements during a flood, want at most %d", n, notifyBurst+1)
	}
	if s.Suppressed() == 0 {
		t.Fatal("suppressed announcements not counted")
	}
	if s.Suppressed() != 0 {
		t.Fatal("Suppressed didn't reset")
	}
	// After the window passes, announcements resume.
	clock = clock.Add(2 * notifyWindow)
	before := announced.Load()
	s.Allow(key.NewNode().Public())
	if announced.Load() != before+1 {
		t.Fatal("announcements didn't resume after the window")
	}
}

func TestDefaultPath(t *testing.T) {
	for in, want := range map[string]string{
		"":                                    "",
		filepath.Join("cfg", "host-key.json"): filepath.Join("cfg", "friends.json"),
		filepath.Join("cfg", "a.json"):        filepath.Join("cfg", "a.friends.json"),
		filepath.Join("cfg", "b"):             filepath.Join("cfg", "b.friends.json"),
	} {
		if got := DefaultPath(in); got != want {
			t.Errorf("DefaultPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDamagedFileHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "friends.json")
	os.WriteFile(path, []byte("{oops"), 0o600)
	_, err := Load(path, false, save)
	if err == nil || !strings.Contains(err.Error(), "delete it") {
		t.Fatalf("err = %v, want a recovery hint", err)
	}
}

// Rename finds friends by ID only and names only allowed ones, so a name
// can't pick out someone else, and naming lets nobody in.
func TestRename(t *testing.T) {
	var fail atomic.Bool
	path := filepath.Join(t.TempDir(), "friends.json")
	s, _ := Load(path, false, func(p string, b []byte) error {
		if fail.Load() {
			return os.ErrPermission
		}
		return save(p, b)
	})
	a, b, pending := key.NewNode().Public(), key.NewNode().Public(), key.NewNode().Public()
	s.Allow(a)
	s.Allow(b)
	s.Allow(pending)
	if _, err := s.Approve(ID(a), "Alice"); err != nil {
		t.Fatal(err)
	}
	// b's name is a's ID and a new name: `allow <a> Bob` would find b.
	if _, err := s.Approve(ID(b), ID(a)+" Bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Block(ID(b)); err != nil {
		t.Fatal(err)
	}

	if e, err := s.Rename(strings.ToUpper(ID(a)[:6]), "  Bob  "); err != nil || e.Key != a || e.Name != "Bob" || e.Status != Allowed {
		t.Fatalf("Rename = %+v, %v", e, err)
	}
	if s.Allow(b) {
		t.Fatal("renaming let a blocked friend in")
	}
	for name, c := range map[string]struct{ id, name string }{
		"blocked":    {ID(b), "Robert"},
		"pending":    {ID(pending), "Pat"},
		"by name":    {"bob", "Robert"},
		"unknown":    {"ffffffffff", "Robert"},
		"no name":    {ID(a), " "},
		"hex name":   {ID(a), "ada"},
		"taken name": {ID(a), ID(a) + " BOB"},
	} {
		if _, err := s.Rename(c.id, c.name); err == nil {
			t.Errorf("%s: renamed", name)
		}
	}

	fail.Store(true)
	if _, err := s.Rename(ID(a), "Robert"); err == nil {
		t.Fatal("an unsaved name was given")
	}
	if e, _ := s.Lookup(ID(a)); e.Name != "Bob" {
		t.Fatalf("after a failed save the name is %q", e.Name)
	}

	open, _ := Load("", true, nil)
	guest := key.NewNode().Public()
	open.Allow(guest)
	if _, err := open.Rename(ID(guest), "Guest"); err == nil {
		t.Fatal("named an -open guest")
	}
}

// Guests -open let in stay listed, so the host can always kick them: none
// is forgotten to make room, and newcomers past MaxOpen are refused.
func TestOpenGuestsNeverForgotten(t *testing.T) {
	s, _ := Load("", true, nil)
	clock := time.Unix(1000, 0)
	s.now = func() time.Time { return clock }
	first := key.NewNode().Public()
	if !s.Allow(first) {
		t.Fatal("open mode refused the first guest")
	}
	for range MaxOpen + 20 {
		clock = clock.Add(time.Millisecond)
		s.Allow(key.NewNode().Public())
	}
	if n := len(s.List()); n != MaxOpen {
		t.Fatalf("%d guests listed, want %d", n, MaxOpen)
	}
	if _, err := s.Block(ID(first)); err != nil {
		t.Fatalf("the first guest can't be kicked: %v", err)
	}
	if s.Allow(first) {
		t.Fatal("kicked guest readmitted")
	}
	if n := s.OpenRefused(); n != 21 {
		t.Fatalf("%d newcomers refused, want 21", n)
	}
	if s.OpenRefused() != 0 {
		t.Fatal("OpenRefused didn't reset")
	}

	// A kick made room for one more; past it, a newcomer asking again
	// and again is counted once.
	if !s.Allow(key.NewNode().Public()) {
		t.Fatal("a kick didn't make room")
	}
	late := key.NewNode().Public()
	for range 5 {
		if s.Allow(late) {
			t.Fatal("a newcomer got in past the cap")
		}
	}
	if n := s.OpenRefused(); n != 1 {
		t.Fatalf("one newcomer asking 5 times counted %d times", n)
	}
}

// A key whose ID starts like a friend's can't be approved by the
// friend's shortened ID, even once the friend's request is forgotten.
func TestApproveNeedsWholeID(t *testing.T) {
	s, _ := Load("", false, nil)
	friend := key.NewNode().Public()
	s.Allow(friend)
	twin := key.NewNode().Public()
	for ID(twin)[:2] != ID(friend)[:2] {
		twin = key.NewNode().Public()
	}
	s.Allow(twin)
	prefix := ID(friend)[:2]
	if _, err := s.Approve(prefix, ""); err == nil {
		t.Fatal("an ambiguous prefix approved someone")
	}
	s.mu.Lock()
	delete(s.entries, friend) // the friend's request was forgotten
	s.mu.Unlock()
	if _, err := s.Approve(prefix, ""); err == nil || !strings.Contains(err.Error(), "whole ID") {
		t.Fatalf("a shortened ID approved the twin: %v", err)
	}
	if s.Allow(twin) {
		t.Fatal("the twin got in")
	}

	// Nor once the host has denied the twin.
	if _, err := s.Block(ID(twin)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(prefix, ""); err == nil {
		t.Fatal("a shortened ID let the blocked twin in")
	}
	if _, err := s.Approve(ID(twin), ""); err != nil {
		t.Fatalf("the whole ID didn't: %v", err)
	}

	// A kicked friend comes back by name, but not by a shortened ID.
	pal := key.NewNode().Public()
	s.Allow(pal)
	if _, err := s.Approve(ID(pal), "Pal"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Block("pal"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(ID(pal)[:6], ""); err == nil {
		t.Fatal("a shortened ID let a blocked friend in")
	}
	if _, err := s.Approve("PAL", ""); err != nil {
		t.Fatalf("a blocked friend can't be let back in by name: %v", err)
	}

	// An -open guest needs the whole ID too.
	open, _ := Load("", true, nil)
	guest := key.NewNode().Public()
	open.Allow(guest)
	if _, err := open.Approve(ID(guest)[:6], "Guest"); err == nil {
		t.Fatal("a shortened ID approved an -open guest")
	}
	if _, err := open.Approve(ID(guest), "Guest"); err != nil {
		t.Fatal(err)
	}
}
