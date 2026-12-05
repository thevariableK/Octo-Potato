package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// hostCmd is the command a user should run to recover, including -share
// or -key-file when they don't use the default identity.
func hostCmd(path, flag string) string {
	c := "potato host " + flag
	if name := shareOf(path); name != "" {
		c = "potato host -share " + name + " " + flag
	} else if !isDefaultKeyFile(path) {
		c += fmt.Sprintf(" -key-file %q", path)
	}
	return "`" + c + "`"
}

// loadOrCreateKeys returns the host identity at path.
//
// The primary file is authoritative; a missing or stale backup is rebuilt
// from it, and leftover staging files are removed. When the primary is
// torn or missing:
//   - a staging file whose rotation got past retiring the old backup (the
//     backup is gone, or already matches it) is finished: the user asked
//     for that identity, and the old one has no backup left to restore;
//   - otherwise the backup holds the committed identity. A damaged primary
//     (present but torn) is restored from it automatically. A missing
//     primary is ambiguous (deleted to reset, or lost in a crash), so the
//     user must pick -restore or -new: nothing is resurrected or replaced
//     silently;
//   - with nothing at all, it's a first run.
//
// Transient read errors (a locked file) are returned and nothing is
// touched.
func loadOrCreateKeys(path string, mode keyMode) (hostKeys, error) {
	removeStaleTemps(filepath.Dir(path))
	if mode == keysNew {
		k := newHostKeys()
		return k, commitKeys(path, k)
	}
	staging, bak := stagingPath(path), backupPath(path)
	transient := func(err error) bool {
		return err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errDamaged)
	}
	dropStaging := func() {
		if err := removeIfExists(staging); err != nil {
			log.Printf("warning: couldn't remove the leftover %s (%v); it is ignored while %s is intact", staging, err, path)
		}
	}

	k, err := readKeys(path)
	if err == nil {
		if mode == keysRestore {
			log.Printf("note: -restore: %s is intact, so there is nothing to restore", path)
		}
		// A leftover staging file is from a rotation that either finished
		// (it matches) or never committed: either way the primary wins.
		dropStaging()
		repairBackup(path, k)
		return k, nil
	}
	if transient(err) {
		return hostKeys{}, fmt.Errorf("reading %s: %w", path, err)
	}
	missing := errors.Is(err, os.ErrNotExist)
	state := "is missing"
	if !missing {
		state = "is " + err.Error()
	}

	sk, serr := readKeys(staging)
	if transient(serr) {
		return hostKeys{}, fmt.Errorf("reading %s: %w", staging, serr)
	}
	bk, berr := readKeys(bak)
	if transient(berr) {
		return hostKeys{}, fmt.Errorf("reading %s: %w", bak, berr)
	}

	// A staged identity is the committed one only once the rotation retired
	// the old backup (commitKeys step 2). If the backup still holds a
	// different identity, the rotation never committed.
	if serr == nil && (errors.Is(berr, os.ErrNotExist) || (berr == nil && sameIdentity(bk, sk))) {
		if mode == keysRestore && berr != nil {
			log.Printf("note: -restore: there is no backup; the only saved identity is the one an interrupted key rotation was switching to")
		}
		log.Printf("warning: %s %s after an interrupted key rotation; finishing it with the new identity (friends need the new invite)", path, state)
		if err := commitKeys(path, sk); err != nil {
			return hostKeys{}, err
		}
		dropStaging()
		return sk, nil
	}

	switch {
	case berr == nil && (!missing || mode == keysRestore):
		log.Printf("warning: %s %s; restored the host identity from %s", path, state, bak)
		if err := commitKeys(path, bk); err != nil {
			return hostKeys{}, err
		}
		dropStaging() // from a rotation that never committed
		return bk, nil
	case berr == nil:
		// Coded, so a program can offer the two choices.
		return hostKeys{}, &codedError{Code: codeIdentityMissing, Err: errNeedChoice, Msg: fmt.Sprintf(
			"%s is missing, but %s holds your previous host identity. Run %s to keep your current invite, or %s to start over (old invites stop working)",
			path, bak, hostCmd(path, "-restore"), hostCmd(path, "-new"))}
	case missing && errors.Is(berr, os.ErrNotExist):
		if mode == keysExisting {
			return hostKeys{}, fmt.Errorf("%w: there is no host identity at %s", errNoIdentity, path)
		}
		if mode == keysRestore {
			return hostKeys{}, fmt.Errorf("-restore: there is no backup at %s to restore; run %s to create a new identity", bak, hostCmd(path, "-new"))
		}
		k := newHostKeys() // first run
		return k, commitKeys(path, k)
	case mode == keysRestore:
		return hostKeys{}, fmt.Errorf("-restore: the backup %s is %v and can't be restored; run %s to create a new identity (friends will need the new invite)", bak, berr, hostCmd(path, "-new"))
	}
	return hostKeys{}, fmt.Errorf("%s %s and no usable backup exists (%v). Run %s to create a new identity; friends will need the new invite", path, state, berr, hostCmd(path, "-new"))
}
