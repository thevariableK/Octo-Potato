package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var errCrash = errors.New("simulated crash")

// crashAt makes the first key-file operation named op fail, as if potato
// died right there.
func crashAt(t *testing.T, op string) {
	t.Helper()
	old := keyStep
	hit := false
	keyStep = func(got string) error {
		if got == op && !hit {
			hit = true
			return errCrash
		}
		return nil
	}
	t.Cleanup(func() { keyStep = old })
}

func noCrash(t *testing.T) {
	t.Helper()
	old := keyStep
	keyStep = func(string) error { return nil }
	t.Cleanup(func() { keyStep = old })
}

func pub(k hostKeys) string { return k.Node.Public().String() }

func mustLoad(t *testing.T, path string, mode keyMode) hostKeys {
	t.Helper()
	k, err := loadOrCreateKeys(path, mode)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return k
}

// rotationSteps are the file operations of a rotation, in order, and
// which identity is on record if potato dies just before each one.
var rotationSteps = []struct {
	op        string
	committed string // "old" or "new"
}{
	{stepWriteStaging, "old"},
	{stepRetireBackup, "old"},
	{stepWritePrimary, "old"},
	{stepWriteBackup, "new"},
	{stepRemoveStaging, "new"},
}

// rotateWithCrash commits K1, then runs `-new` dying before op. It returns
// K1 and the identity -new was rotating to.
func rotateWithCrash(t *testing.T, path, op string) (k1, k2 hostKeys) {
	t.Helper()
	noCrash(t)
	k1 = mustLoad(t, path, keysLoad)
	crashAt(t, op)
	k2, err := loadOrCreateKeys(path, keysNew)
	if !errors.Is(err, errCrash) {
		t.Fatalf("rotation err = %v, want the simulated crash", err)
	}
	noCrash(t)
	return k1, k2
}

// After a crash at any step, a clean restart uses the identity on record
// and leaves the backup matching it, with no staging leftovers.
func TestRotationCrashThenRestart(t *testing.T) {
	for _, tc := range rotationSteps {
		t.Run(tc.op, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host-key.json")
			k1, k2 := rotateWithCrash(t, path, tc.op)
			want := map[string]string{"old": pub(k1), "new": pub(k2)}[tc.committed]

			if got := mustLoad(t, path, keysLoad); pub(got) != want {
				t.Fatalf("restart got %s, want the %s identity", pub(got), tc.committed)
			}
			if bk, err := readKeys(backupPath(path)); err != nil || pub(bk) != want {
				t.Fatalf("backup not repaired to the %s identity: %v", tc.committed, err)
			}
			if _, err := os.Stat(stagingPath(path)); !os.IsNotExist(err) {
				t.Fatal("staging file left behind after a clean restart")
			}
			// And from here, a torn primary recovers the same identity.
			os.WriteFile(path, []byte("{garbage"), 0o600)
			if got := mustLoad(t, path, keysLoad); pub(got) != want {
				t.Fatalf("torn primary after restart recovered %s, want %s", pub(got), want)
			}
		})
	}
}

// After a crash at any step, if the primary is then torn or lost before
// any clean restart (the Windows non-atomic rename case), loading has one
// exact expected outcome per step, and never resurrects the identity being
// replaced once the replacement was staged.
func TestRotationCrashThenPrimaryLost(t *testing.T) {
	for _, tc := range rotationSteps {
		for _, damage := range []string{"torn", "missing"} {
			t.Run(tc.op+"/"+damage, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "host-key.json")
				k1, k2 := rotateWithCrash(t, path, tc.op)
				if damage == "torn" {
					os.WriteFile(path, []byte("{garbage"), 0o600)
				} else {
					os.Remove(path)
				}

				// Before the backup is retired, the rotation hasn't committed
				// and the backup holds K1; after, K2 is staged and the old
				// backup is gone, so the rotation is finished.
				uncommitted := tc.op == stepWriteStaging || tc.op == stepRetireBackup
				got, err := loadOrCreateKeys(path, keysLoad)
				switch {
				case uncommitted && damage == "torn":
					if err != nil || pub(got) != pub(k1) {
						t.Fatalf("got %v, %v; want K1 restored from the backup", pub(got), err)
					}
					if _, err := os.Stat(stagingPath(path)); !os.IsNotExist(err) {
						t.Fatal("the uncommitted staging file was kept after restoring")
					}
				case uncommitted && damage == "missing":
					// Indistinguishable from a deliberate delete: ask.
					if !errors.Is(err, errNeedChoice) || !strings.Contains(err.Error(), "-restore") || !strings.Contains(err.Error(), "-new") {
						t.Fatalf("got %v, %v; want a -restore/-new choice", pub(got), err)
					}
					if got := mustLoad(t, path, keysRestore); pub(got) != pub(k1) {
						t.Fatalf("-restore got %s, want K1", pub(got))
					}
				default:
					// K2 is staged: finish the rotation the user asked for.
					if err != nil || pub(got) != pub(k2) {
						t.Fatalf("got %v, %v; want the rotation finished to K2", pub(got), err)
					}
				}
			})
		}
	}
}

// A completed -new can never be undone by recovery.
func TestRevokedIdentityNotRestorable(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	k1 := mustLoad(t, path, keysLoad)
	k2 := mustLoad(t, path, keysNew)
	os.WriteFile(path, []byte("{garbage"), 0o600)
	if got := mustLoad(t, path, keysLoad); pub(got) != pub(k2) || pub(got) == pub(k1) {
		t.Fatalf("recovered %s; want the new identity", pub(got))
	}
	os.Remove(path)
	if got := mustLoad(t, path, keysRestore); pub(got) != pub(k2) {
		t.Fatalf("-restore recovered %s; want the new identity", pub(got))
	}
}

// Deleting host-key.json (the old way to reset) must neither resurrect the
// identity silently nor replace it silently.
func TestDeletedPrimaryNeedsAChoice(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	k1 := mustLoad(t, path, keysLoad)
	os.Remove(path)
	_, err := loadOrCreateKeys(path, keysLoad)
	if !errors.Is(err, errNeedChoice) {
		t.Fatalf("err = %v, want a -restore/-new choice", err)
	}
	if ce := (*codedError)(nil); !errors.As(err, &ce) || ce.Code != codeIdentityMissing {
		t.Fatalf("err = %v, want code %s", err, codeIdentityMissing)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a key file was written without the user choosing")
	}
	if got := mustLoad(t, path, keysNew); pub(got) == pub(k1) {
		t.Fatal("-new kept the old identity")
	}
}

// Files left by an older potato after an interrupted rotation: a valid
// new primary next to a backup of the old identity. Loading keeps the
// primary and replaces the stale backup.
func TestStaleBackupFromOlderVersionReplaced(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	oldK, newK := newHostKeys(), newHostKeys()
	nb, _ := marshalKeys(newK)
	ob, _ := marshalKeys(oldK)
	os.WriteFile(path, nb, 0o600)
	os.WriteFile(backupPath(path), ob, 0o600)

	if got := mustLoad(t, path, keysLoad); pub(got) != pub(newK) {
		t.Fatalf("load got %s", pub(got))
	}
	if bk, _ := readKeys(backupPath(path)); pub(bk) != pub(newK) {
		t.Fatal("stale backup not replaced")
	}
}

func TestMissingPrimaryCases(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	if _, err := loadOrCreateKeys(path, keysRestore); err == nil {
		t.Fatal("-restore with nothing to restore succeeded")
	}
	mustLoad(t, path, keysLoad) // first run
	os.Remove(path)
	os.WriteFile(backupPath(path), []byte("{garbage"), 0o600)
	if _, err := loadOrCreateKeys(path, keysLoad); err == nil || !strings.Contains(err.Error(), "potato host -new") {
		t.Fatalf("missing primary + damaged backup: %v", err)
	}
}

// A backup that can't be read (e.g. locked) is never deleted, even by a
// rotation that would otherwise retire it.
func TestUnreadableBackupNeverRetired(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	mustLoad(t, path, keysLoad)
	bak := backupPath(path)
	os.Remove(bak)
	if err := os.Mkdir(bak, 0o700); err != nil { // unreadable as a file
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeys(path, keysNew); err == nil {
		t.Fatal("rotation went ahead past an unreadable backup")
	}
	if st, err := os.Stat(bak); err != nil || !st.IsDir() {
		t.Fatal("unreadable backup was removed")
	}
}

func TestStaleTempFilesRemoved(t *testing.T) {
	noCrash(t)
	dir := t.TempDir()
	stale := filepath.Join(dir, ".potato-123.tmp")
	fresh := filepath.Join(dir, ".potato-456.tmp")
	os.WriteFile(stale, []byte("secret"), 0o600)
	os.WriteFile(fresh, []byte("in progress"), 0o600)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(stale, old, old)
	mustLoad(t, filepath.Join(dir, "host-key.json"), keysLoad)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale temp file with key material left behind")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("removed a temp file that may belong to a write in progress")
	}
}

// An uncommitted staging file that couldn't be removed must never take
// over later: with the backup restored to K1, a torn primary recovers K1.
func TestLeftoverStagingNeverOverridesCommitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-key.json")
	k1, k2 := rotateWithCrash(t, path, stepWritePrimary) // primary K1, staging K2, no backup
	mustLoad(t, path, keysLoad)                          // restart: backup repaired to K1
	// Simulate a staging file the restart couldn't delete.
	b, _ := marshalKeys(k2)
	os.WriteFile(stagingPath(path), b, 0o600)
	os.WriteFile(path, []byte("{garbage"), 0o600)
	if got := mustLoad(t, path, keysLoad); pub(got) != pub(k1) {
		t.Fatalf("got %s; a leftover uncommitted rotation replaced the working identity", pub(got))
	}
}

// A staging file that can't be read is an error, not "no staging".
func TestUnreadableStagingIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-key.json")
	rotateWithCrash(t, path, stepRetireBackup) // staging K2, backup K1, primary K1
	os.Remove(stagingPath(path))
	os.Mkdir(stagingPath(path), 0o700) // unreadable as a file
	os.WriteFile(path, []byte("{garbage"), 0o600)
	if _, err := loadOrCreateKeys(path, keysLoad); err == nil {
		t.Fatal("recovered past an unreadable staging file")
	}
}

// Once the primary is written, a failing backup write doesn't fail the
// rotation (which would invite a second -new); the next load repairs it.
func TestBackupFailureAfterCommitIsOnlyAWarning(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	mustLoad(t, path, keysLoad)
	bak := backupPath(path)
	old := keyStep
	keyStep = func(op string) error {
		if op == stepWriteBackup {
			// Make the real write fail: a directory where the file goes.
			os.Remove(bak)
			os.Mkdir(bak, 0o700)
		}
		return nil
	}
	k2, err := loadOrCreateKeys(path, keysNew)
	keyStep = old
	if err != nil {
		t.Fatalf("rotation failed after committing: %v", err)
	}
	os.Remove(bak)
	if got := mustLoad(t, path, keysLoad); pub(got) != pub(k2) {
		t.Fatal("committed identity not kept")
	}
	if bk, err := readKeys(bak); err != nil || pub(bk) != pub(k2) {
		t.Fatalf("backup not repaired on the next load: %v", err)
	}
}

func TestRestoreWithIntactPrimaryIsHarmless(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	k1 := mustLoad(t, path, keysLoad)
	if got := mustLoad(t, path, keysRestore); pub(got) != pub(k1) {
		t.Fatal("-restore changed an intact identity")
	}
}

func TestRecoveryHintsNameTheKeyFile(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "custom-key.json")
	mustLoad(t, path, keysLoad)
	os.Remove(path)
	_, err := loadOrCreateKeys(path, keysLoad)
	if err == nil || !strings.Contains(err.Error(), "-key-file") || !strings.Contains(err.Error(), "custom-key.json") {
		t.Fatalf("hint doesn't point at the custom key file: %v", err)
	}
	os.WriteFile(backupPath(path), []byte("{garbage"), 0o600)
	if _, err := loadOrCreateKeys(path, keysRestore); err == nil || !strings.Contains(err.Error(), "can't be restored") {
		t.Fatalf("-restore with a damaged backup: %v", err)
	}
}

// Recovering an interrupted rotation (after the old backup was retired and
// before the primary was written) must remove host-key.json.new so later
// deletion of host-key.json still asks -restore/-new instead of silently
// resurrecting the key.
func TestRotationRecoveryRemovesStagingAndKeepsResetChoice(t *testing.T) {
	noCrash(t)
	path := filepath.Join(t.TempDir(), "host-key.json")
	_, k2 := rotateWithCrash(t, path, stepWritePrimary)
	os.Remove(path)

	got := mustLoad(t, path, keysLoad)
	if pub(got) != pub(k2) {
		t.Fatalf("recovered %s, want %s", pub(got), pub(k2))
	}
	if _, err := os.Stat(stagingPath(path)); !os.IsNotExist(err) {
		t.Fatal("staging file left behind after rotation recovery")
	}

	// Deleting the primary now must return errNeedChoice, not silently restore.
	os.Remove(path)
	if _, err := loadOrCreateKeys(path, keysLoad); !errors.Is(err, errNeedChoice) {
		t.Fatalf("after removing primary: err = %v, want errNeedChoice", err)
	}
}
