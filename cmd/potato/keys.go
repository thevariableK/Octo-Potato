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

func defaultKeyFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "potato", "host-key.json")
}

func backupPath(path string) string { return path + ".bak" }

// writeFileAtomic replaces path with b so that a crash leaves either the old
// or the new contents, never a torn file. The temp file is created 0600.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".host-key-*.tmp")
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

// saveKeys writes k to path, first keeping the current file (if it is
// valid) as path.bak so a later corruption can be recovered from.
func saveKeys(path string, k hostKeys) error {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil {
		if _, err := decodeKeys(old); err == nil {
			if err := writeFileAtomic(backupPath(path), old); err != nil {
				return fmt.Errorf("backing up %s: %w", path, err)
			}
		}
	}
	return writeFileAtomic(path, b)
}

func decodeKeys(b []byte) (hostKeys, error) {
	var k hostKeys
	if err := json.Unmarshal(b, &k); err != nil {
		return k, err
	}
	if k.Node.IsZero() || k.PSK.IsZero() {
		return k, errors.New("missing node or psk key")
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
		if !errors.Is(err, os.ErrNotExist) {
			bk, berr := readKeys(backupPath(path))
			if berr == nil {
				log.Printf("warning: %s is damaged (%v); restored the host identity from %s", path, err, backupPath(path))
				return bk, writeFileAtomic(path, mustMarshal(bk))
			}
			return hostKeys{}, fmt.Errorf("reading %s: %v; no usable backup (%v). Use -new to start over, which revokes old invites", path, err, berr)
		}
		// path is missing. Don't silently fall back to an old backup:
		// a deleted key file is how a user might reset by hand.
	}
	k := hostKeys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
	return k, saveKeys(path, k)
}

func mustMarshal(k hostKeys) []byte {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		panic(err)
	}
	return b
}
