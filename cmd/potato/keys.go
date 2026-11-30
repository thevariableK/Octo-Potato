package main

import (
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

// writeFileAtomic replaces path with b so that a crash leaves either the old
// or the new contents, never a torn file. The temp file is created 0600.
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

// saveKeys writes k to path and mirrors it to path.bak. The backup always
// holds the current identity (never an older, possibly revoked one), so
// restoring from it brings back exactly the invite that was last valid.
func saveKeys(path string, k hostKeys) error {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, b); err != nil {
		return err
	}
	if err := writeFileAtomic(backupPath(path), b); err != nil {
		return fmt.Errorf("backing up %s: %w", path, err)
	}
	return nil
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

// loadOrCreateKeys loads the host identity from path, falling back to its
// backup if the main file is damaged, or creates a new identity if neither
// exists or fresh is set.
func loadOrCreateKeys(path string, fresh bool) (hostKeys, error) {
	if !fresh {
		k, err := readKeys(path)
		if err == nil {
			return k, nil
		}
		switch {
		case errors.Is(err, errDamaged):
			bk, berr := readKeys(backupPath(path))
			if berr == nil {
				log.Printf("warning: %s is %v; restored the host identity from %s", path, err, backupPath(path))
				return bk, saveKeys(path, bk)
			}
			return hostKeys{}, fmt.Errorf("%s is %v, and the backup is unusable (%v). Use -new to start over, which revokes old invites", path, err, berr)
		case !errors.Is(err, os.ErrNotExist):
			// An I/O error, e.g. the file is locked. Don't touch anything.
			return hostKeys{}, fmt.Errorf("reading %s: %w", path, err)
		}
		// path is missing. A deleted key file is how a user might reset by
		// hand, so don't resurrect the backup; saveKeys below replaces it.
	}
	// New identity: saveKeys overwrites the backup too, so the revoked
	// identity can never be restored.
	k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
	return k, saveKeys(path, k)
}
