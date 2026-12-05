// Package launcher adds potato's server entries to the SPT/Tushonka
// launcher, so a friend doesn't have to type 127.0.0.1:6969 by hand.
//
// The launcher keeps its settings in
// <SPT folder>\SPT_Runtime\user\Launcher\LauncherSettings.json. Two things
// about it shape this package (see SP-Tushonka/launcher, ConfigHelper.cs):
//
//   - It loads the file once at startup and rewrites the whole file from
//     memory whenever it saves, so an edit made while it runs is lost.
//     Callers must check it isn't running (Running).
//   - If the file doesn't parse, it silently resets every setting to
//     defaults. So this package never writes anything it didn't read
//     successfully, and it keeps the value of every field it doesn't own
//     (formatting and key order may change; the launcher doesn't care).
//
// Entries potato adds have a ServerId starting with "potato-", which is how
// Remove finds them again.
package launcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// IDPrefix marks server entries potato owns.
const IDPrefix = "potato-"

// ProcessName is the SPT/Tushonka launcher's executable. Tushonka kept the
// name: SPTushonka.Launcher.csproj sets AssemblyName to SPT.Launcher.
const ProcessName = "SPT.Launcher.exe"

// relPaths are where the settings file sits relative to the folders a user
// might point at: the SPT install folder, or its SPT_Runtime folder.
var relPaths = []string{
	filepath.Join("SPT_Runtime", "user", "Launcher", "LauncherSettings.json"),
	filepath.Join("user", "Launcher", "LauncherSettings.json"),
}

// ErrNotFound means no launcher settings file was found.
var ErrNotFound = errors.New("SPT launcher settings not found")

// Find returns the settings file for the first candidate that has one. A
// candidate may be the file itself, the SPT folder, or SPT_Runtime.
func Find(candidates ...string) (string, error) {
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() && strings.EqualFold(filepath.Base(c), "LauncherSettings.json") {
			return c, nil
		}
		for _, rel := range relPaths {
			p := filepath.Join(c, rel)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	return "", ErrNotFound
}

// Server is one launcher server entry.
type Server struct {
	Name      string `json:"Name"`
	IpAddress string `json:"IpAddress"`
	ServerId  string `json:"ServerId"`
}

// settings is the file split into the part we edit and everything else,
// kept as raw JSON.
type settings struct {
	fields  map[string]json.RawMessage
	servers []json.RawMessage
}

func load(path string) (*settings, []byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s doesn't exist; start the SPT launcher once so it creates its settings", path)
	}
	if err != nil {
		return nil, nil, err
	}
	s := &settings{}
	// The launcher writes UTF-8 without a BOM, but tolerate one.
	body := bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if err := json.Unmarshal(body, &s.fields); err != nil {
		return nil, nil, fmt.Errorf("%s isn't valid JSON (%v); not touching it", path, err)
	}
	if s.fields == nil {
		return nil, nil, fmt.Errorf("%s is empty; not touching it", path)
	}
	if rs, ok := s.fields["Servers"]; ok && string(rs) != "null" {
		if err := json.Unmarshal(rs, &s.servers); err != nil {
			return nil, nil, fmt.Errorf("%s: unexpected Servers list (%v); not touching it", path, err)
		}
	}
	return s, raw, nil
}

func serverID(r json.RawMessage) string {
	var v struct {
		ServerId string `json:"ServerId"`
	}
	json.Unmarshal(r, &v)
	return v.ServerId
}

func (s *settings) encode() ([]byte, error) {
	servers := s.servers
	if servers == nil {
		servers = []json.RawMessage{}
	}
	rs, err := json.Marshal(servers)
	if err != nil {
		return nil, err
	}
	s.fields["Servers"] = rs
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep paths and names readable, as the launcher writes them
	enc.SetIndent("", "  ")
	if err := enc.Encode(s.fields); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Change describes what Add or Remove did (or would do, in a dry run).
type Change struct {
	Path    string
	Added   []Server
	Updated []Server
	Removed []string // ServerIds
	Backup  string   // backup written, if any
	// Entry, from Add, is srv's entry as the list now holds it: an
	// existing one keeps the name the user may have given it.
	Entry Server
}

// Changed reports whether the file was (or would be) modified.
func (c Change) Changed() bool {
	return len(c.Added)+len(c.Updated)+len(c.Removed) > 0
}

// Add makes sure srv is in the launcher's server list. An existing entry
// with the same ServerId keeps its name (the user may have renamed it) and
// any other fields; only its address is updated. Other potato entries
// pointing at the same local address are removed: they belong to hosts
// this forwarder no longer reaches, so picking one would silently connect
// to srv's host under the wrong name. srv.ServerId must start with
// IDPrefix. With dryRun, nothing is written.
func Add(path string, srv Server, dryRun bool) (Change, error) {
	if !strings.HasPrefix(srv.ServerId, IDPrefix) {
		return Change{}, fmt.Errorf("launcher.Add: ServerId %q must start with %q", srv.ServerId, IDPrefix)
	}
	path, unlock, err := lockSettings(path, dryRun)
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	s, raw, err := load(path)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Path: path}
	found := false
	kept := s.servers[:0:0]
	for _, r := range s.servers {
		var cur Server
		json.Unmarshal(r, &cur)
		switch {
		case cur.ServerId == srv.ServerId:
			found = true
			if cur.IpAddress != srv.IpAddress {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(r, &fields); err != nil {
					return ch, err
				}
				fields["IpAddress"], _ = json.Marshal(srv.IpAddress)
				if r, err = json.Marshal(fields); err != nil {
					return ch, err
				}
				cur.IpAddress = srv.IpAddress
				ch.Updated = append(ch.Updated, cur)
			}
			ch.Entry = cur
		case strings.HasPrefix(cur.ServerId, IDPrefix) && cur.IpAddress == srv.IpAddress:
			ch.Removed = append(ch.Removed, cur.ServerId)
			continue
		}
		kept = append(kept, r)
	}
	s.servers = kept
	if !found {
		entry, err := json.Marshal(srv)
		if err != nil {
			return ch, err
		}
		s.servers = append(s.servers, entry)
		ch.Added = append(ch.Added, srv)
		ch.Entry = srv
	}
	return ch, s.write(path, raw, &ch, dryRun)
}

// Remove deletes every entry potato added. With dryRun, nothing is written.
func Remove(path string, dryRun bool) (Change, error) {
	path, unlock, err := lockSettings(path, dryRun)
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	s, raw, err := load(path)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Path: path}
	kept := s.servers[:0:0]
	for _, r := range s.servers {
		if id := serverID(r); strings.HasPrefix(id, IDPrefix) {
			ch.Removed = append(ch.Removed, id)
			continue
		}
		kept = append(kept, r)
	}
	s.servers = kept
	return ch, s.write(path, raw, &ch, dryRun)
}

// BackupPath is where the settings are saved before potato first edits
// them.
func BackupPath(path string) string { return path + ".potato-backup" }

func (s *settings) write(path string, orig []byte, ch *Change, dryRun bool) error {
	if !ch.Changed() || dryRun {
		return nil
	}
	out, err := s.encode()
	if err != nil {
		return err
	}
	// Keep the user's original settings from before potato's first edit;
	// later edits don't overwrite it.
	bak := BackupPath(path)
	if _, err := os.Stat(bak); errors.Is(err, os.ErrNotExist) {
		if err := writeAtomic(bak, orig); err != nil {
			return fmt.Errorf("backing up %s: %w", path, err)
		}
		ch.Backup = bak
	}
	return writeAtomic(path, out)
}

// writeAtomic replaces path with b, keeping the existing file's mode.
func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".potato-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if st, err := os.Stat(path); err == nil {
		tmp.Chmod(st.Mode().Perm())
	}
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

// lockSettings resolves symlinks (so the real file is updated, not replaced
// by a copy) and takes a lock file next to it, so two potato processes
// editing at once can't lose each other's entries. Stale locks from a
// crashed process are broken after lockStale.
func lockSettings(path string, dryRun bool) (string, func(), error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if dryRun {
		return path, func() {}, nil
	}
	lock := path + ".potato-lock"
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return path, func() { os.Remove(lock) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return path, nil, fmt.Errorf("locking %s: %w", path, err)
		}
		if st, serr := os.Stat(lock); serr == nil && time.Since(st.ModTime()) > lockStale {
			// Serialize stale-lock reclamation through a sibling lockfile and
			// re-check mtime under it, so two contenders can't delete a fresh
			// lock the winner just created.
			if reclaimStaleLock(lock) && !time.Now().After(deadline) {
				continue
			}
		}
		if time.Now().After(deadline) {
			return path, nil, fmt.Errorf("another potato is editing %s; try again", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// reclaimStaleLock removes lock only if it is still older than lockStale
// while holding a sibling reclaim lock. It reports whether lock was removed.
func reclaimStaleLock(lock string) bool {
	reclaim := lock + ".reclaim"
	rf, err := os.OpenFile(reclaim, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			if st, serr := os.Stat(reclaim); serr == nil && time.Since(st.ModTime()) > lockStale {
				_ = os.Remove(reclaim)
			}
		}
		return false
	}
	rf.Close()
	defer os.Remove(reclaim)
	st, err := os.Stat(lock)
	if err != nil || time.Since(st.ModTime()) <= lockStale {
		return false
	}
	return os.Remove(lock) == nil
}

var (
	lockWait  = 5 * time.Second
	lockStale = 30 * time.Second
)
