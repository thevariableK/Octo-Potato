package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errCrash = errors.New("simulated crash")

// crashAt makes the key file operation op (its n-th occurrence, from 1)
// fail, as if potato died right there.
func crashAt(t *testing.T, op string, n int) {
	t.Helper()
	seen := 0
	old := keyStep
	keyStep = func(got string) error {
		if got == op {
			seen++
			if seen == n {
				return errCrash
			}
		}
		return nil
	}
	t.Cleanup(func() { keyStep = old })
}

func noCrash(t *testing.T) {
	old := keyStep
	keyStep = func(string) error { return nil }
	t.Cleanup(func() { keyStep = old })
}

func pub(k hostKeys) string { return k.Node.Public().String() }

// TestRotationInterruptedAtEachStep rotates K1 -> K2 (`potato host -new`)
// and crashes before each file operation in turn. Afterwards, restarting
// must yield the committed identity (K1 if the crash came before the new
// primary was written, K2 after), and so must recovering after the primary
// is then damaged. The revoked identity must never come back once K2 is
// committed.
func TestRotationInterruptedAtEachStep(t *testing.T) {
	for _, tc := range []struct {
		step      string
		committed string // "old" or "new"
	}{
		{stepRetireBackup, "old"},
		{stepWritePrimary, "old"},
		{stepWriteBackup, "new"},
	} {
		t.Run(tc.step, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host-key.json")
			noCrash(t)
			k1, err := loadOrCreateKeys(path, false)
			if err != nil {
				t.Fatal(err)
			}

			crashAt(t, tc.step, 1)
			k2, err := loadOrCreateKeys(path, true)
			if !errors.Is(err, errCrash) {
				t.Fatalf("rotation err = %v, want the simulated crash", err)
			}
			want := pub(k1)
			if tc.committed == "new" {
				want = pub(k2)
			}

			// Damage the primary right away (no clean restart in between):
			// recovery must never produce the replaced identity.
			if err := os.WriteFile(path, []byte("{garbage"), 0o600); err != nil {
				t.Fatal(err)
			}
			noCrash(t)
			got, err := loadOrCreateKeys(path, false)
			if err == nil && pub(got) != want {
				t.Fatalf("after crash at %s + damage: got %s, want committed %s (old=%s)", tc.step, pub(got), want, pub(k1))
			}
			if err != nil && tc.committed == "old" {
				// The old identity's backup is gone only if it was retired,
				// which the crash prevented here.
				if tc.step == stepRetireBackup {
					t.Fatalf("lost the committed identity: %v", err)
				}
			}
		})

		t.Run(tc.step+"/restart", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host-key.json")
			noCrash(t)
			k1, _ := loadOrCreateKeys(path, false)
			crashAt(t, tc.step, 1)
			k2, _ := loadOrCreateKeys(path, true)
			want := pub(k1)
			if tc.committed == "new" {
				want = pub(k2)
			}

			// A clean restart sees the committed identity and repairs the
			// backup to match it...
			noCrash(t)
			got, err := loadOrCreateKeys(path, false)
			if err != nil || pub(got) != want {
				t.Fatalf("restart: %v, %v; want %s", pub(got), err, want)
			}
			bk, err := readKeys(backupPath(path))
			if err != nil || pub(bk) != want {
				t.Fatalf("backup not repaired: %v, %v", bk, err)
			}
			// ...so damaging or losing the primary afterwards recovers it.
			for _, damage := range []func() error{
				func() error { return os.WriteFile(path, []byte("{garbage"), 0o600) },
				func() error { return os.Remove(path) },
			} {
				if err := damage(); err != nil {
					t.Fatal(err)
				}
				got, err := loadOrCreateKeys(path, false)
				if err != nil || pub(got) != want {
					t.Fatalf("recovery: %v, %v; want %s", pub(got), err, want)
				}
			}
		})
	}
}

// A failed backup write right after a rotation, followed by damage to the
// primary, must give reset instructions rather than the revoked identity.
func TestFailedBackupThenDamagedPrimary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-key.json")
	noCrash(t)
	k1, _ := loadOrCreateKeys(path, false)
	crashAt(t, stepWriteBackup, 1)
	loadOrCreateKeys(path, true)
	noCrash(t)
	os.WriteFile(path, []byte("{garbage"), 0o600)
	got, err := loadOrCreateKeys(path, false)
	if err == nil {
		if pub(got) == pub(k1) {
			t.Fatal("restored the revoked identity")
		}
		t.Fatalf("recovered %s from nowhere", pub(got))
	}
	if !strings.Contains(err.Error(), "potato host -new") {
		t.Fatalf("error lacks reset instructions: %v", err)
	}
}

// Files left by an older potato after an interrupted rotation: a valid
// new primary next to a backup of the old identity. Loading keeps the
// primary and replaces the stale backup.
func TestStaleBackupFromOlderVersionReplaced(t *testing.T) {
	noCrash(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "host-key.json")
	oldK, _ := loadOrCreateKeys(filepath.Join(dir, "old.json"), false)
	newK, _ := loadOrCreateKeys(filepath.Join(dir, "new.json"), false)
	nb, _ := marshalKeys(newK)
	ob, _ := marshalKeys(oldK)
	os.WriteFile(path, nb, 0o600)
	os.WriteFile(backupPath(path), ob, 0o600)

	got, err := loadOrCreateKeys(path, false)
	if err != nil || pub(got) != pub(newK) {
		t.Fatalf("load: %v, %v", pub(got), err)
	}
	if bk, _ := readKeys(backupPath(path)); pub(bk) != pub(newK) {
		t.Fatal("stale backup not replaced")
	}
	os.Remove(path)
	if got, _ := loadOrCreateKeys(path, false); pub(got) != pub(newK) {
		t.Fatal("recovered the stale identity")
	}
}

// Missing primary and missing backup together is a first run; missing
// primary with a damaged backup is an explicit error.
func TestMissingPrimaryCases(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	if _, err := loadOrCreateKeys(path, false); err != nil {
		t.Fatalf("first run: %v", err)
	}
	os.Remove(path)
	os.WriteFile(backupPath(path), []byte("{garbage"), 0o600)
	if _, err := loadOrCreateKeys(path, false); err == nil || !strings.Contains(err.Error(), "-new") {
		t.Fatalf("missing primary + damaged backup: %v", err)
	}
}
