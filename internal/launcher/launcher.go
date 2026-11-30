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
)

// IDPrefix marks server entries potato owns.
const IDPrefix = "potato-"

// ProcessName is the SPT launcher's executable.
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
}

// Changed reports whether the file was (or would be) modified.
func (c Change) Changed() bool {
	return len(c.Added)+len(c.Updated)+len(c.Removed) > 0
}

// Add makes sure srv is in the launcher's server list: added if missing,
// updated in place if an entry with the same ServerId exists. srv.ServerId
// must start with IDPrefix. With dryRun, nothing is written.
func Add(path string, srv Server, dryRun bool) (Change, error) {
	if !strings.HasPrefix(srv.ServerId, IDPrefix) {
		return Change{}, fmt.Errorf("launcher.Add: ServerId %q must start with %q", srv.ServerId, IDPrefix)
	}
	s, raw, err := load(path)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Path: path}
	entry, err := json.Marshal(srv)
	if err != nil {
		return ch, err
	}
	found := false
	for i, r := range s.servers {
		if serverID(r) != srv.ServerId {
			continue
		}
		found = true
		var cur Server
		json.Unmarshal(r, &cur)
		if cur != srv {
			s.servers[i] = entry
			ch.Updated = append(ch.Updated, srv)
		}
	}
	if !found {
		s.servers = append(s.servers, entry)
		ch.Added = append(ch.Added, srv)
	}
	return ch, s.write(path, raw, &ch, dryRun)
}

// Remove deletes every entry potato added. With dryRun, nothing is written.
func Remove(path string, dryRun bool) (Change, error) {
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

func writeAtomic(path string, b []byte) error {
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
