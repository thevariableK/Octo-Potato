package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// hostKeys is persisted so the invite stays the same across restarts. The
// address embeds the full DERP region, so that is pinned too; otherwise a
// restart could pick a different "nearest" region and change the invite.
type hostKeys struct {
	Node   key.NodePrivate      `json:"node"`
	PSK    tailcat.PresharedKey `json:"psk"`
	Region *tailcfg.DERPRegion  `json:"region,omitempty"`
}

func defaultKeyFile() string { return configFile("host-key.json") }

func defaultClientKeyFile() string { return configFile("client-key.json") }

func configFile(name string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "potato", name)
}

// clientKey is a friend's persistent identity, so a host's approval sticks
// across sessions.
type clientKey struct {
	Node key.NodePrivate `json:"node"`
}

// loadOrCreateClientKey returns the identity stored at path, creating it if
// missing. Unlike the host key there is no backup: losing it only means
// asking the host to approve the new ID.
func loadOrCreateClientKey(path string) (key.NodePrivate, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		var k clientKey
		if err := json.Unmarshal(b, &k); err != nil || k.Node.IsZero() {
			return key.NodePrivate{}, fmt.Errorf("%s is damaged; delete it to get a new ID (the host will need to approve it)", path)
		}
		return k.Node, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return key.NodePrivate{}, fmt.Errorf("reading %s: %w", path, err)
	}
	k := clientKey{Node: key.NewNode()}
	b, err = json.MarshalIndent(k, "", "  ")
	if err != nil {
		return key.NodePrivate{}, err
	}
	return k.Node, writeFileAtomic(path, b)
}

func backupPath(path string) string { return path + ".bak" }

// writeFileAtomic replaces path with b via a synced temp file and a rename
// in the same directory. On Unix the rename is atomic. On Windows Go makes
// no such promise (see os.Rename), so a crash mid-rename may leave path
// missing or damaged; the host key's backup protocol (commitKeys) is what
// makes that recoverable. The temp file is created 0600.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".potato-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// keyStep is called before each file operation on the host key files,
// with the operation's name. Tests make it fail to simulate a crash at
// that point; in normal runs it does nothing.
var keyStep = func(op string) error { return nil }

const (
	stepRetireBackup = "retire-backup"
	stepWritePrimary = "write-primary"
	stepWriteBackup  = "write-backup"
)

func marshalKeys(k hostKeys) ([]byte, error) { return json.MarshalIndent(k, "", "  ") }

func sameIdentity(a, b hostKeys) bool {
	return a.Node.Public() == b.Node.Public() && a.PSK == b.PSK
}

// commitKeys makes k the host identity on disk. Rotations are ordered so
// that no interruption can ever let a restore bring back the replaced
// identity:
//
//  1. If the backup holds a different identity (or is unreadable), it is
//     removed first.
//  2. The primary is written. This is the commit point: from here on, k is
//     the identity.
//  3. The backup is written to match.
//
// Interrupted before 2, the old identity is still committed in the
// primary and the backup is merely missing; interrupted after, k is
// committed and the backup is missing. Either way the backup never holds a
// different identity than the last committed one, and loading repairs a
// missing backup from the primary. Saves that keep the identity (pinning
// the region) skip step 1.
func commitKeys(path string, k hostKeys) error {
	b, err := marshalKeys(k)
	if err != nil {
		return err
	}
	bak := backupPath(path)
	if old, err := readKeys(bak); (err == nil && !sameIdentity(old, k)) || (err != nil && !errors.Is(err, os.ErrNotExist)) {
		if err := keyStep(stepRetireBackup); err != nil {
			return err
		}
		if err := os.Remove(bak); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("retiring %s: %w", bak, err)
		}
	}
	if err := keyStep(stepWritePrimary); err != nil {
		return err
	}
	if err := writeFileAtomic(path, b); err != nil {
		return err
	}
	if err := keyStep(stepWriteBackup); err != nil {
		return err
	}
	if err := writeFileAtomic(bak, b); err != nil {
		return fmt.Errorf("backing up %s: %w", path, err)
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
		// Possibly just locked; leave it alone this time.
		return
	}
	if old, derr := decodeKeys(got); err == nil && derr == nil && !sameIdentity(old, k) {
		log.Printf("note: %s held a different identity than %s (left by an interrupted rotation); replacing it", bak, path)
	}
	if err := keyStep(stepWriteBackup); err != nil {
		return
	}
	if err := writeFileAtomic(bak, want); err != nil {
		log.Printf("warning: couldn't update the key backup %s: %v", bak, err)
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

// loadOrCreateKeys returns the committed host identity at path, creating
// one on first run, or a new one if fresh is set (revoking old invites).
//
// The primary file is authoritative. If it is damaged or missing (a crash
// mid-replace on Windows can leave it so), the backup is used: by
// commitKeys's ordering it never holds an identity other than the last
// committed one. Transient read errors (a locked file) are returned as-is
// and nothing is touched. To start over deliberately, use -new.
func loadOrCreateKeys(path string, fresh bool) (hostKeys, error) {
	if fresh {
		k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
		return k, commitKeys(path, k)
	}
	k, err := readKeys(path)
	if err == nil {
		repairBackup(path, k)
		return k, nil
	}
	missing := errors.Is(err, os.ErrNotExist)
	if !missing && !errors.Is(err, errDamaged) {
		// An I/O error, e.g. the file is locked. Don't touch anything.
		return hostKeys{}, fmt.Errorf("reading %s: %w", path, err)
	}
	bk, berr := readKeys(backupPath(path))
	switch {
	case berr == nil:
		why := "is " + err.Error()
		if missing {
			why = "is missing"
		}
		log.Printf("warning: %s %s; restored the host identity from %s (use -new to start over instead)", path, why, backupPath(path))
		return bk, commitKeys(path, bk)
	case missing && errors.Is(berr, os.ErrNotExist):
		// First run.
		k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
		return k, commitKeys(path, k)
	case !errors.Is(berr, os.ErrNotExist) && !errors.Is(berr, errDamaged):
		return hostKeys{}, fmt.Errorf("reading %s: %w", backupPath(path), berr)
	}
	state := "is " + err.Error()
	if missing {
		state = "is missing"
	}
	return hostKeys{}, fmt.Errorf("%s %s and no usable backup exists (%v). Run `potato host -new` to create a new identity; friends will need the new invite", path, state, berr)
}
