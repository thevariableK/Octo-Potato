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

// IDLen is the length of a client ID in hex characters.
const IDLen = 10

// ID returns the short, human-friendly identifier for a client key: the
// first 5 bytes of the key in hex. It is what hosts and friends read to
// each other, so it is short; lookups accept any unambiguous prefix of it,
// except to let someone new in (see Approve).
func ID(k key.NodePublic) string {
	raw := k.Raw32()
	return hex.EncodeToString(raw[:IDLen/2])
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
	// Transient marks an open-mode admission: allowed for this run only,
	// never saved.
	Transient bool `json:"-"`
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

// Limits on what strangers holding the invite can make the host do.
const (
	// MaxPending caps remembered pending clients; the oldest is forgotten.
	MaxPending = 64
	// MaxOpen caps the guests -open has let in and the host hasn't
	// approved or kicked. They stay connected, so none is forgotten to
	// make room, which would leave a connected guest the host can no
	// longer see or kick: newcomers past the cap are refused instead,
	// until a kick or an approval makes room.
	MaxOpen = 256
	// maxRefusedSeen caps the refused newcomers remembered for counting.
	maxRefusedSeen = 1024
	// notifyBurst pending announcements are allowed per notifyWindow.
	notifyBurst  = 5
	notifyWindow = time.Minute
)

// ErrNotSaved wraps a save failure for a change that still took effect in
// memory (blocks, which must not fail open). It lasts until restart.
var ErrNotSaved = errors.New("not saved")

// Store is the host's allow/block list. It is safe for concurrent use.
// Create one with Load; set OnPending before the server starts.
type Store struct {
	// Path is where the list is saved; empty keeps it in memory only.
	Path string
	// Open admits any client not blocked, without approval.
	Open bool
	// OnPending, if set, is called when an unknown client first asks to
	// connect (in open mode, when it first connects), rate limited to a
	// few per minute; see Suppressed. It runs on tailcat's goroutine and
	// must not block.
	OnPending func(Entry)
	// Save writes data to Path atomically. Required if Path is set.
	Save func(path string, data []byte) error

	now func() time.Time // for tests

	mu         sync.Mutex
	entries    map[key.NodePublic]*Entry
	notified   []time.Time // recent OnPending calls
	suppressed int         // announcements skipped since last Suppressed call
	// openRefused holds newcomers refused for MaxOpen; see OpenRefused.
	openRefused map[key.NodePublic]struct{}
}

// Load reads the list from path. A missing file is an empty list. If path
// is set, save is how changes are written back.
func Load(path string, open bool, save func(string, []byte) error) (*Store, error) {
	s := &Store{Path: path, Open: open, Save: save, now: time.Now, entries: map[key.NodePublic]*Entry{}}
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
		return nil, fmt.Errorf("%s is damaged (%v). Fix it, or delete it to start over; friends will then need approving again", path, err)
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

// DefaultPath is the friends file belonging to a host key file: next to it
// and named after it, so hosts with different keys in one folder don't
// share (and overwrite) each other's approvals.
func DefaultPath(hostKeyFile string) string {
	if hostKeyFile == "" {
		return ""
	}
	dir, base := filepath.Split(hostKeyFile)
	if base == "host-key.json" {
		return filepath.Join(dir, "friends.json")
	}
	return filepath.Join(dir, strings.TrimSuffix(base, filepath.Ext(base))+".friends.json")
}

// Allow is the tailcat.Server.AllowClient hook.
func (s *Store) Allow(k key.NodePublic) bool {
	s.mu.Lock()
	e, ok := s.entries[k]
	notify := false
	if !ok {
		if s.Open && s.openCountLocked() >= MaxOpen {
			// Refused clients ask again about once a second: count each once.
			if s.openRefused == nil {
				s.openRefused = map[key.NodePublic]struct{}{}
			}
			if len(s.openRefused) < maxRefusedSeen {
				s.openRefused[k] = struct{}{}
			}
			s.mu.Unlock()
			return false
		}
		// Record newcomers even in open mode, so the host can see who
		// came in and kick them.
		e = &Entry{Key: k, Status: Pending, Since: s.now()}
		if s.Open {
			e.Status, e.Transient = Allowed, true
		}
		s.entries[k] = e
		s.prunePendingLocked()
		notify = s.takeNotifyLocked()
	}
	cp := *e
	s.mu.Unlock()
	if notify && s.OnPending != nil {
		s.OnPending(cp)
	}
	return cp.Status == Allowed
}

// prunePendingLocked forgets the oldest pending entries beyond MaxPending,
// so strangers generating keys can't grow the list without bound. Guests
// -open let in are never forgotten: they are connected (see MaxOpen).
func (s *Store) prunePendingLocked() {
	var pending []*Entry
	for _, e := range s.entries {
		if e.Status == Pending {
			pending = append(pending, e)
		}
	}
	if len(pending) <= MaxPending {
		return
	}
	slices.SortFunc(pending, func(a, b *Entry) int { return a.Since.Compare(b.Since) })
	for _, e := range pending[:len(pending)-MaxPending] {
		delete(s.entries, e.Key)
	}
}

func (s *Store) openCountLocked() int {
	n := 0
	for _, e := range s.entries {
		if e.Transient {
			n++
		}
	}
	return n
}

// OpenRefused returns how many newcomers (each counted once, however
// often they asked) -open refused for MaxOpen since the last call, and
// resets the count.
func (s *Store) OpenRefused() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.openRefused)
	s.openRefused = nil
	return n
}

func (s *Store) takeNotifyLocked() bool {
	now := s.now()
	s.notified = slices.DeleteFunc(s.notified, func(t time.Time) bool { return now.Sub(t) > notifyWindow })
	if len(s.notified) >= notifyBurst {
		s.suppressed++
		return false
	}
	s.notified = append(s.notified, now)
	return true
}

// Suppressed returns how many pending announcements were skipped by the
// rate limit since the last call, and resets the count.
func (s *Store) Suppressed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.suppressed
	s.suppressed = 0
	return n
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

// Blocked reports whether client k is blocked: kicked or denied. The
// tunnel serves only clients Allow let in, so this is what tells whether
// one may still use the service; a guest no longer listed still may.
func (s *Store) Blocked(k key.NodePublic) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[k]
	return ok && e.Status == Blocked
}

// Lookup returns the client whose name matches q (ignoring case), or whose
// ID starts with q.
func (s *Store) Lookup(q string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.lookupLocked(q)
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
	// Names are unique and can't look like IDs (see checkName), so a name
	// match and an ID match never compete.
	for _, e := range s.entries {
		if e.Name != "" && strings.EqualFold(e.Name, q) {
			return e, nil
		}
	}
	var match []*Entry
	for _, e := range s.entries {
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

func isHex(s string) bool {
	_, err := hex.DecodeString(s + strings.Repeat("0", len(s)%2))
	return err == nil
}

// checkName rejects names that would make lookups ambiguous.
func (s *Store) checkName(name string, self *Entry) error {
	if isHex(name) {
		return fmt.Errorf("name %q looks like an ID; pick a name with a letter outside a-f", name)
	}
	for _, e := range s.entries {
		if e != self && strings.EqualFold(e.Name, name) {
			return fmt.Errorf("%s is already called %q", ID(e.Key), e.Name)
		}
	}
	return nil
}

// Approve allows the client matching q, optionally naming it. Anyone not
// already a friend (pending, let in by -open for this run, or blocked)
// must be named by their whole ID, or a blocked friend by their name: an
// ID is short, so whoever holds the invite can make a key whose ID starts
// like a friend's, and a shortened one could approve them. That holds for
// a key the host denied, too, once the friend's own request is gone.
func (s *Store) Approve(q, name string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.lookupLocked(q)
	if err != nil {
		return Entry{}, err
	}
	if q := strings.TrimSpace(q); (e.Status != Allowed || e.Transient) &&
		!strings.EqualFold(q, ID(e.Key)) && (e.Name == "" || !strings.EqualFold(q, e.Name)) {
		return Entry{}, fmt.Errorf("to let someone new or blocked in, type their whole ID (%d characters), as `list` shows it", IDLen)
	}
	name = strings.TrimSpace(name)
	if name != "" {
		if err := s.checkName(name, e); err != nil {
			return Entry{}, err
		}
	}
	prev := *e
	e.Status, e.Transient, e.Since = Allowed, false, s.now()
	if name != "" {
		e.Name = name
	}
	if err := s.saveLocked(); err != nil {
		*e = prev // an approval that can't be saved doesn't happen
		return Entry{}, err
	}
	return *e, nil
}

// Rename names the allowed friend whose ID starts with id. Unlike
// Approve, it finds them by ID only and changes nothing but the name: a
// name can't pick out another friend, and nobody who isn't allowed gets
// in by being named.
func (s *Store) Rename(id, name string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || !isHex(id) {
		return Entry{}, fmt.Errorf("%q isn't an ID; type `list` to see them", id)
	}
	var match []*Entry
	for _, e := range s.entries {
		if strings.HasPrefix(ID(e.Key), id) {
			match = append(match, e)
		}
	}
	switch len(match) {
	case 0:
		return Entry{}, fmt.Errorf("no friend %q; type `list` to see them", id)
	case 1:
	default:
		return Entry{}, fmt.Errorf("%q matches %d friends; type more of the ID", id, len(match))
	}
	e := match[0]
	if e.Status != Allowed || e.Transient {
		return Entry{}, fmt.Errorf("%s isn't an allowed friend; `allow` them first", ID(e.Key))
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Entry{}, errors.New("give the new name")
	}
	if err := s.checkName(name, e); err != nil {
		return Entry{}, err
	}
	prev := e.Name
	e.Name = name
	if err := s.saveLocked(); err != nil {
		e.Name = prev // a name that can't be saved isn't given
		return Entry{}, err
	}
	return *e, nil
}

// Block denies the client matching q from now on. If saving fails the
// block still applies until restart, and the error wraps ErrNotSaved:
// a kick must never fail open.
func (s *Store) Block(q string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.lookupLocked(q)
	if err != nil {
		return Entry{}, err
	}
	e.Status, e.Transient, e.Since = Blocked, false, s.now()
	if err := s.saveLocked(); err != nil {
		return *e, fmt.Errorf("%w: %v", ErrNotSaved, err)
	}
	return *e, nil
}

func (s *Store) saveLocked() error {
	if s.Path == "" {
		return nil
	}
	f := fileFormat{Allowed: []Entry{}, Blocked: []Entry{}} // [] not null in JSON
	for _, e := range s.entries {
		switch {
		case e.Transient:
		case e.Status == Allowed:
			f.Allowed = append(f.Allowed, *e)
		case e.Status == Blocked:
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
