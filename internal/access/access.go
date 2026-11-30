// Package access decides which friends may connect to a host.
//
// An invite address alone is a bearer secret: anyone who sees it can try to
// connect. Each joining client therefore has its own persistent node key,
// and the host keeps a list of approved and blocked keys. Unknown clients
// are held as pending until the host approves or denies them (unless the
// store is open, in which case everyone with the invite gets in).
package access

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tailscale.com/types/key"
)

// ID returns the short, human-friendly identifier for a client key: the
// first 5 bytes of the key in hex. It is what hosts and friends read to
// each other, so it is short; lookups accept any unambiguous prefix of it.
func ID(k key.NodePublic) string {
	raw := k.Raw32()
	return hex.EncodeToString(raw[:5])
}

// Status is a client's standing with the host.
type Status int

const (
	Unknown Status = iota
	Pending
	Allowed
	Blocked
)

func (s Status) String() string {
	return [...]string{"unknown", "pending", "allowed", "blocked"}[s]
}

// Entry is a client the host knows about.
type Entry struct {
	Key    key.NodePublic `json:"key"`
	Name   string         `json:"name,omitempty"`
	Status Status         `json:"-"`
	Since  time.Time      `json:"since"`
}

// Label is the name if set, else the ID.
func (e Entry) Label() string {
	if e.Name != "" {
		return e.Name + " (" + ID(e.Key) + ")"
	}
	return ID(e.Key)
}

type fileFormat struct {
	Allowed []Entry `json:"allowed"`
	Blocked []Entry `json:"blocked"`
}

// Store is the host's allow/block list. It is safe for concurrent use.
// Create one with Load; set OnPending before the server starts.
type Store struct {
	// Path is where the list is saved; empty keeps it in memory only.
	Path string
	// Open admits any client not blocked, without approval.
	Open bool
	// OnPending, if set, is called once when an unknown client first asks
	// to connect (in open mode, when it first connects). It runs on
	// tailcat's goroutine and must not block.
	OnPending func(Entry)
	// Save writes data to Path atomically. Required if Path is set.
	Save func(path string, data []byte) error

	mu      sync.Mutex
	entries map[key.NodePublic]*Entry
}

// Load reads the list from path. A missing file is an empty list. If path
// is set, save is how changes are written back.
func Load(path string, open bool, save func(string, []byte) error) (*Store, error) {
	s := &Store{Path: path, Open: open, Save: save, entries: map[key.NodePublic]*Entry{}}
	if path == "" {
		return s, nil
	}
	if save == nil {
		return nil, errors.New("access.Load: save func required with a path")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileFormat
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	for _, list := range []struct {
		es []Entry
		st Status
	}{{f.Allowed, Allowed}, {f.Blocked, Blocked}} {
		for _, e := range list.es {
			if e.Key.IsZero() {
				continue
			}
			e.Status = list.st
			s.entries[e.Key] = &e
		}
	}
	return s, nil
}

// DefaultPath is the friends file next to the host key file.
func DefaultPath(hostKeyFile string) string {
	if hostKeyFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(hostKeyFile), "friends.json")
}

// Allow is the tailcat.Server.AllowClient hook.
func (s *Store) Allow(k key.NodePublic) bool {
	s.mu.Lock()
	e, ok := s.entries[k]
	isNew := !ok
	if isNew {
		// Record newcomers even in open mode, so the host can see who
		// came in and kick them.
		e = &Entry{Key: k, Status: Pending, Since: time.Now()}
		s.entries[k] = e
	}
	cp := *e
	allow := e.Status == Allowed || (e.Status == Pending && s.Open)
	s.mu.Unlock()
	if isNew && s.OnPending != nil {
		s.OnPending(cp)
	}
	return allow
}

// List returns all known clients, pending first, then allowed, then
// blocked, each sorted by ID.
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, *e)
	}
	order := map[Status]int{Pending: 0, Allowed: 1, Blocked: 2}
	slices.SortFunc(out, func(a, b Entry) int {
		if d := order[a.Status] - order[b.Status]; d != 0 {
			return d
		}
		return strings.Compare(ID(a.Key), ID(b.Key))
	})
	return out
}

// Lookup returns the client whose ID starts with prefix (or whose name
// matches, ignoring case).
func (s *Store) Lookup(prefix string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.lookupLocked(prefix)
	if err != nil {
		return Entry{}, err
	}
	return *e, nil
}

func (s *Store) lookupLocked(q string) (*Entry, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, errors.New("which friend? give an ID or name")
	}
	var match []*Entry
	for _, e := range s.entries {
		if strings.EqualFold(e.Name, q) {
			return e, nil
		}
		if strings.HasPrefix(ID(e.Key), strings.ToLower(q)) {
			match = append(match, e)
		}
	}
	switch len(match) {
	case 0:
		return nil, fmt.Errorf("no friend %q; type `list` to see them", q)
	case 1:
		return match[0], nil
	}
	return nil, fmt.Errorf("%q matches %d friends; type more of the ID", q, len(match))
}

// Approve allows the client matching q, optionally naming it.
func (s *Store) Approve(q, name string) (Entry, error) {
	return s.set(q, Allowed, name)
}

// Block denies the client matching q from now on.
func (s *Store) Block(q string) (Entry, error) {
	return s.set(q, Blocked, "")
}

func (s *Store) set(q string, st Status, name string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.lookupLocked(q)
	if err != nil {
		return Entry{}, err
	}
	prev := *e
	e.Status = st
	e.Since = time.Now()
	if name != "" {
		e.Name = name
	}
	if err := s.saveLocked(); err != nil {
		*e = prev
		return Entry{}, err
	}
	return *e, nil
}

func (s *Store) saveLocked() error {
	if s.Path == "" {
		return nil
	}
	f := fileFormat{Allowed: []Entry{}, Blocked: []Entry{}} // [] not null in JSON
	for _, e := range s.entries {
		switch e.Status {
		case Allowed:
			f.Allowed = append(f.Allowed, *e)
		case Blocked:
			f.Blocked = append(f.Blocked, *e)
		}
	}
	byID := func(a, b Entry) int { return strings.Compare(ID(a.Key), ID(b.Key)) }
	slices.SortFunc(f.Allowed, byID)
	slices.SortFunc(f.Blocked, byID)
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return s.Save(s.Path, b)
}
