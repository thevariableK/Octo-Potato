package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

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
	dir := configDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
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
	stored, err := readClientKey(path)
	if !errors.Is(err, os.ErrNotExist) {
		return stored, err
	}
	// Only first-time callers need the lock, and a join holds it only
	// while it creates the key: while it's busy, wait for that key.
	deadline := time.Now().Add(clientKeyWait)
	for {
		lock, err := tryLock(path + ".lock")
		switch {
		case err == nil:
			defer lock.Release()
			return createClientKey(path)
		case !errors.Is(err, errLocked):
			// No locks here (some network file systems, say): creating
			// without replacing still leaves every join with one key.
			return createClientKey(path)
		case time.Now().After(deadline):
			return key.NodePrivate{}, fmt.Errorf("another potato join has been creating %s for %v; try again", path, clientKeyWait)
		}
		time.Sleep(lockRetryWait)
		if stored, err := readClientKey(path); !errors.Is(err, os.ErrNotExist) {
			return stored, err
		}
	}
}

// clientKeyWait bounds how long a first join waits for another one that
// is creating the client key. That takes a moment, but an antivirus scan
// or a slow disk can stretch it. A variable for tests.
var clientKeyWait = 10 * time.Second

// createClientKey saves a new client key at path and returns it, unless
// a key is there already: then it returns that one.
func createClientKey(path string) (key.NodePrivate, error) {
	// A join that held the lock before may just have saved one.
	stored, err := readClientKey(path)
	if !errors.Is(err, os.ErrNotExist) {
		return stored, err
	}
	// ReadFile also reports not-exist for a dangling symlink. Preserve it.
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = fmt.Errorf("%s exists but can't be read; check the client key file", path)
		}
		return stored, err
	}
	k := clientKey{Node: key.NewNode()}
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return stored, err
	}
	// Without the lock, another join may save its key first: keep that.
	if err := createFileAtomic(path, b); errors.Is(err, os.ErrExist) {
		return readClientKey(path)
	} else if err != nil {
		return stored, err
	}
	return k.Node, nil
}

func readClientKey(path string) (key.NodePrivate, error) {
	var k clientKey
	b, err := os.ReadFile(path)
	if err != nil {
		return k.Node, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &k); err != nil || k.Node.IsZero() {
		return key.NodePrivate{}, fmt.Errorf("%s is damaged; delete it to get a new ID (the host will need to approve it)", path)
	}
	return k.Node, nil
}

// createFileAtomic is writeFileAtomic, except that it fails with an error
// matching os.ErrExist if path exists, so of two writers only one wins.
// Where links aren't supported, it falls back to writeFileAtomic.
func createFileAtomic(path string, b []byte) error {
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
	err = os.Link(tmp.Name(), path)
	switch {
	case err == nil, errors.Is(err, os.ErrExist):
		return err
	case fileExists(path):
		return os.ErrExist
	}
	return os.Rename(tmp.Name(), path)
}

func backupPath(path string) string { return path + ".bak" }

// writeFileAtomic replaces path with b via a synced temp file and a rename
// in the same directory. On Unix the rename is atomic. On Windows Go makes
// no such promise (see os.Rename), so a crash mid-rename may leave path
// missing or damaged; the host key protocol (commitKeys, with its staging
// and backup files) is what makes that recoverable. The temp file is 0600.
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
