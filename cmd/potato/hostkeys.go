package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"
)

// keyStep is called before each file operation on the host key files,
// with the operation's name. Tests make it fail to simulate a crash at
// that point; in normal runs it does nothing.
var keyStep = func(op string) error { return nil }

const (
	stepWriteStaging  = "write-staging"
	stepRetireBackup  = "retire-backup"
	stepWritePrimary  = "write-primary"
	stepWriteBackup   = "write-backup"
	stepRemoveStaging = "remove-staging"
)

// stagingPath holds a new identity while a rotation is in progress.
func stagingPath(path string) string { return path + ".new" }

func marshalKeys(k hostKeys) ([]byte, error) { return json.MarshalIndent(k, "", "  ") }

func sameIdentity(a, b hostKeys) bool {
	return a.Node.Public() == b.Node.Public() && a.PSK == b.PSK
}

func step(op string, f func() error) error {
	if err := keyStep(op); err != nil {
		return err
	}
	return f()
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// commitKeys makes k the host identity on disk.
//
// A rotation (k differs from the identity on disk) is ordered so that no
// interruption can let a restore bring back the replaced identity, and a
// torn primary is still recoverable:
//
//  1. k is written to the staging file.
//  2. The backup of the old identity is removed.
//  3. The primary is written. This is the commit point.
//  4. The backup is written to match.
//  5. The staging file is removed.
//
// So the backup never holds an identity the user tried to replace. If the
// primary is lost or torn during 3 (on Windows a rename isn't guaranteed
// atomic), loading finds k in the staging file and finishes the rotation.
// Saves that keep the identity (pinning the region) just write the
// primary, then the backup.
func commitKeys(path string, k hostKeys) error {
	b, err := marshalKeys(k)
	if err != nil {
		return err
	}
	bak, staging := backupPath(path), stagingPath(path)

	rotating := false
	if cur, err := readKeys(path); err == nil && !sameIdentity(cur, k) {
		rotating = true
	}
	old, berr := readKeys(bak)
	switch {
	case berr == nil && !sameIdentity(old, k):
		rotating = true
	case berr != nil && !errors.Is(berr, os.ErrNotExist) && !errors.Is(berr, errDamaged):
		// Possibly locked. Never delete or overwrite what we can't read.
		return fmt.Errorf("reading %s: %w", bak, berr)
	}

	if rotating {
		if err := step(stepWriteStaging, func() error { return writeFileAtomic(staging, b) }); err != nil {
			return err
		}
	}
	if rotating || errors.Is(berr, errDamaged) {
		if err := step(stepRetireBackup, func() error { return removeIfExists(bak) }); err != nil {
			return fmt.Errorf("retiring %s: %w", bak, err)
		}
	}
	if err := step(stepWritePrimary, func() error { return writeFileAtomic(path, b) }); err != nil {
		return err
	}
	// Committed. Failures from here on are only warnings: k is the
	// identity, and the next load repairs the backup and removes the
	// staging file. Reporting failure would invite a second -new.
	if err := afterCommit(stepWriteBackup, func() error { return writeFileAtomic(bak, b) }); err != nil {
		return err
	}
	if rotating || fileExists(staging) {
		return afterCommit(stepRemoveStaging, func() error { return removeIfExists(staging) })
	}
	return nil
}

// afterCommit runs a post-commit step. A real failure is logged, not
// returned; only a simulated crash (tests) stops the sequence.
func afterCommit(op string, f func() error) error {
	if err := keyStep(op); err != nil {
		return err
	}
	if err := f(); err != nil {
		log.Printf("warning: %s step failed (%v); it will be repaired on the next start", op, err)
	}
	return nil
}

// saveKeys stores k, e.g. after pinning the region.
func saveKeys(path string, k hostKeys) error { return commitKeys(path, k) }

// repairBackup makes the backup match the committed primary k, if it
// doesn't already. A failure is only logged: the primary is fine.
func repairBackup(path string, k hostKeys) {
	bak := backupPath(path)
	want, err := marshalKeys(k)
	if err != nil {
		return
	}
	got, err := os.ReadFile(bak)
	if err == nil && bytes.Equal(got, want) {
		return
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return // possibly just locked; leave it alone this time
	}
	if old, derr := decodeKeys(got); err == nil && derr == nil && !sameIdentity(old, k) {
		log.Printf("note: %s held a different identity than %s (left by an interrupted rotation); replacing it", bak, path)
	}
	if err := step(stepWriteBackup, func() error { return writeFileAtomic(bak, want) }); err != nil {
		log.Printf("warning: couldn't update the key backup %s: %v", bak, err)
	}
}

// staleTempAge is how old a leftover temp file must be before cleanup
// removes it; younger ones may belong to a write in progress.
var staleTempAge = time.Minute

// removeStaleTemps deletes temp files a crashed write left in dir. They
// can hold key material.
func removeStaleTemps(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, ".potato-*.tmp"))
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil && time.Since(st.ModTime()) > staleTempAge {
			os.Remove(m)
		}
	}
}

// errDamaged marks key file contents that exist but can't be decoded, as
// opposed to I/O errors such as a file briefly locked by antivirus.
var errDamaged = errors.New("damaged")

func decodeKeys(b []byte) (hostKeys, error) {
	var k hostKeys
	if err := json.Unmarshal(b, &k); err != nil {
		return k, fmt.Errorf("%w: %v", errDamaged, err)
	}
	if k.Node.IsZero() || k.PSK.IsZero() {
		return k, fmt.Errorf("%w: missing node or psk key", errDamaged)
	}
	return k, nil
}

func readKeys(path string) (hostKeys, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return hostKeys{}, err
	}
	return decodeKeys(b)
}

// keyMode says how loadOrCreateKeys treats the files on disk.
type keyMode int

const (
	keysLoad    keyMode = iota // use the committed identity
	keysNew                    // -new: rotate to a fresh identity
	keysRestore                // -restore: primary missing, use the backup
	// keysExisting uses the committed identity like keysLoad, finishing an
	// interrupted rotation or repairing a torn primary from its backup,
	// but never creates one: nothing on disk is an error, not a first run.
	keysExisting
)

// errNoIdentity is keysExisting finding no host identity at all.
var errNoIdentity = errors.New("no host identity")

// errNeedChoice is returned when the primary key file is missing but a
// backup exists: the user may have deleted it to reset, or a crash lost it.
var errNeedChoice = errors.New("need -restore or -new")

// codeIdentityMissing is errNeedChoice's code.
const codeIdentityMissing = "identity-missing"

func newHostKeys() hostKeys {
	return hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
}
