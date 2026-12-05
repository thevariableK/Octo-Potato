package main

import (
	"encoding/json"
	"errors"
	"fmt"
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
	return loadOrCreateClientKeyTry(path, 3)
}

// loadOrCreateClientKeyTry is loadOrCreateClientKey, reading the key
// another join wrote first at most tries times: a name that exists but
// can't be opened (a link to nothing, say) would otherwise loop.
func loadOrCreateClientKeyTry(path string, tries int) (key.NodePrivate, error) {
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
	// Two joins starting together must end up with the same ID: only the
	// first key written is kept, and the other join reads it.
	if err := createFileAtomic(path, b); errors.Is(err, os.ErrExist) {
		if tries <= 1 {
			return key.NodePrivate{}, fmt.Errorf("%s exists but can't be read; delete it to get a new ID (the host will need to approve it)", path)
		}
		return loadOrCreateClientKeyTry(path, tries-1)
	} else if err != nil {
		return key.NodePrivate{}, err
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
