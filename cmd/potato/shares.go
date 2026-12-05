package main

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// A named share (potato host -share <name>) keeps its own host identity,
// guest list and service record in shares/<name>/ under the config folder.
// Its lock lives in locks/<name>.lock, outside the share folder, so
// removing a share never removes the file another process is locking.
//
// Plain `potato host` keeps the legacy files in the config folder itself,
// with a service record (share.json) that is compared on each start but
// never replayed, and host.lock as its lock. Explicit -key-file/-friends
// is scripted mode: no record, a lock beside the key file, and the caller
// manages the guest list.

var shareNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// checkShareName rejects names that aren't safe as a folder name on every
// platform: only lowercase letters, digits, - and _, and no Windows device
// names.
func checkShareName(name string) error {
	if !shareNameRE.MatchString(name) {
		if shareNameRE.MatchString(strings.ToLower(name)) {
			return fmt.Errorf("share name %q: use lowercase (%q)", name, strings.ToLower(name))
		}
		return fmt.Errorf("share name %q: use 1-32 lowercase letters, digits, - or _, starting with a letter or digit", name)
	}
	switch name {
	case "con", "prn", "aux", "nul":
		return fmt.Errorf("share name %q is reserved on Windows; pick another", name)
	}
	if len(name) == 4 && (strings.HasPrefix(name, "com") || strings.HasPrefix(name, "lpt")) && name[3] >= '0' && name[3] <= '9' {
		return fmt.Errorf("share name %q is reserved on Windows; pick another", name)
	}
	return nil
}

func configDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "potato")
}

func sharesDir() string                { return filepath.Join(configDir(), "shares") }
func shareDir(name string) string      { return filepath.Join(sharesDir(), name) }
func shareLockPath(name string) string { return filepath.Join(configDir(), "locks", name+".lock") }
func legacyLockPath() string           { return filepath.Join(configDir(), "host.lock") }

// sameName reports whether file names a and b are the same name: on
// Windows, case doesn't matter.
func sameName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// samePath reports whether a and b name the same file, however each was
// spelled (relative or absolute, and on Windows in any case).
func samePath(a, b string) bool {
	if aa, err := filepath.Abs(a); err == nil {
		a = aa
	}
	if bb, err := filepath.Abs(b); err == nil {
		b = bb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// isDefaultKeyFile reports whether p is the legacy host key, however it
// was spelled.
func isDefaultKeyFile(p string) bool {
	d := defaultKeyFile()
	return p != "" && d != "" && samePath(p, d)
}

// shareOf returns the share name whose host key is at path, or "".
func shareOf(path string) string {
	if configDir() == "" || !sameName(filepath.Base(path), "host-key.json") {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	dir := filepath.Dir(filepath.Clean(abs))
	if !samePath(filepath.Dir(dir), sharesDir()) {
		return ""
	}
	// Share names are lowercase; Windows finds the folder in any case.
	name := filepath.Base(dir)
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
	}
	if checkShareName(name) != nil {
		return ""
	}
	return name
}

// hostOpts is what `potato host` was asked to do.
type hostOpts struct {
	tcp, udp, target string
	backend          uint
	set              map[string]bool // flags given on the command line
	keyFile, friends string
	share            string
	createOnly       bool
	// app is -app: an ID from the catalog, or "custom". Empty when not
	// given: a saved share keeps its app, anything else is custom.
	app  string
	open bool
	// keepGuests is a bare -keep-guests: reach the existing audience with
	// whatever this start changes. keepDigest is -keep-guests=<digest>:
	// only the change and audience a refusal described, rechecked here.
	keepGuests bool
	keepDigest string
	mode       keyMode
}

// hostSetup is a host ready to start: locked, with its guest list, keys
// and the service it shares, already recorded.
type hostSetup struct {
	share       string
	rec         serviceRecord
	keyFile     string
	friendsPath string
	store       *access.Store
	keys        hostKeys
	lock        *fileLock
	recordPath  string // "" in scripted mode
	// tag is the app ID the invite carries; "" for the untagged invites of
	// plain `potato host`, whose meaning older friends already know.
	tag string
	// profile is the catalog entry for the shared app, if it has one.
	profile *apps.Profile
	// fikaDefaults reports that nothing said what to share, so the
	// long-standing defaults (Fika's ports) apply.
	fikaDefaults bool
}

// resend reports whether the ports changed since friends were last shown
// an invite: old invites carry the earlier ones.
func (h *hostSetup) resend() bool { return h.rec.LastInvite != nil }

func (h *hostSetup) Release() { h.lock.Release() }

func approvedCount(s *access.Store) int {
	n := 0
	for _, e := range s.List() {
		if e.Status == access.Allowed && !e.Transient {
			n++
		}
	}
	return n
}

// lockFor returns the lock that guards the identity in keyFile, and how to
// name that identity to people. It depends only on the key file, so every
// way of starting the same identity takes the same lock.
func lockFor(keyFile string) (path, who string) {
	switch {
	case keyFile == "":
		return "", ""
	case isDefaultKeyFile(keyFile):
		return legacyLockPath(), "the default host identity"
	case shareOf(keyFile) != "":
		return shareLockPath(shareOf(keyFile)), fmt.Sprintf("share %q", shareOf(keyFile))
	}
	return keyFile + ".lock", keyFile
}

// lockRetries and lockRetryWait let a start ride out `potato shares`,
// which holds a lock for a moment to see whether a host is running.
var (
	lockRetries   = 20
	lockRetryWait = 25 * time.Millisecond
)

// takeLock takes the lock at path, reporting a running host as share-busy.
func takeLock(path, who string) (*fileLock, error) {
	for i := 0; ; i++ {
		l, err := tryLock(path)
		switch {
		case err == nil:
			return l, nil
		case !errors.Is(err, errLocked):
			return nil, fmt.Errorf("locking %s: %w", path, err)
		case i >= lockRetries:
			return nil, &codedError{Code: "share-busy", Msg: fmt.Sprintf("another potato is already using %s; stop it first", who)}
		}
		time.Sleep(lockRetryWait)
	}
}

// errNoService refuses a start that doesn't say what to share, for an
// identity that has never shared anything.
var errNoService = &codedError{Code: "no-service", Msg: "say what to share: an app (`potato host -app <id>`; `potato apps` lists them) or your server's ports (for example `potato host -tcp 7777 -udp 7777`)"}

// identityExists reports whether key file k (or its backup, or a key being
// written) is there: the identity was made by an earlier start.
func identityExists(k string) bool {
	return k != "" && (fileExists(k) || fileExists(backupPath(k)) || fileExists(stagingPath(k)))
}

// defaultRecord is what plain `potato host` shared before records existed.
func defaultRecord() serviceRecord {
	tcp, _ := invite.ParsePorts(defaultTCP)
	udp, _ := invite.ParsePorts(defaultUDP)
	return newRecord(appCustom, netip.MustParseAddr("127.0.0.1"), tcp, udp, tcp[0])
}

// prepareHost takes the identity's lock, loads its guest list and service
// record, decides whether the requested service may be shared with the
// existing audience, loads the keys and records the service. Nothing is
// shared yet; on error nothing stays locked.
func prepareHost(o hostOpts) (_ *hostSetup, err error) {
	if o.set == nil {
		o.set = map[string]bool{}
	}
	if o.app != "" {
		if o.app != appCustom {
			if _, ok := apps.Lookup(o.app); !ok {
				return nil, fmt.Errorf("host: unknown app %q; `potato apps` lists the ones this potato knows, and -app custom shares the ports you give", o.app)
			}
			if o.share == "" {
				// Each app gets its own identity and guest list.
				o.share = o.app
			}
		}
		if o.set["key-file"] || o.set["friends"] {
			return nil, errors.New("host: -app can't be combined with -key-file or -friends")
		}
	}
	hs := &hostSetup{share: o.share}
	if o.createOnly && o.share == "" {
		return nil, errors.New("host: -create-only needs a named share")
	}
	legacy := false
	switch {
	case o.share != "":
		if o.set["key-file"] || o.set["friends"] {
			return nil, errors.New("host: -share keeps its own identity and guest list, so it can't be combined with -key-file or -friends")
		}
		if err := checkShareName(o.share); err != nil {
			return nil, err
		}
		if configDir() == "" {
			return nil, errors.New("host: -share needs a config folder, and none was found")
		}
		dir := shareDir(o.share)
		hs.keyFile = filepath.Join(dir, "host-key.json")
		hs.friendsPath = filepath.Join(dir, "friends.json")
		hs.recordPath = filepath.Join(dir, "share.json")
	default:
		hs.keyFile = o.keyFile
		hs.friendsPath = cmp.Or(o.friends, access.DefaultPath(o.keyFile))
		if isDefaultKeyFile(o.keyFile) && !o.set["key-file"] && !o.set["friends"] {
			legacy = true
			hs.recordPath = filepath.Join(filepath.Dir(o.keyFile), "share.json")
		}
		if (o.keepGuests || o.keepDigest != "") && hs.recordPath == "" {
			return nil, errors.New("host: -keep-guests applies to saved shares; with -key-file or -friends you manage the guest list yourself")
		}
	}

	if lockPath, who := lockFor(hs.keyFile); lockPath != "" {
		l, lerr := takeLock(lockPath, who)
		scripted := lockPath == hs.keyFile+".lock"
		switch {
		case lerr != nil && scripted && errorCode(lerr) == "":
			// A script's key may sit in a folder potato can't write to;
			// that worked before locks existed, so keep it working.
			log.Printf("warning: %v; starting without protection against a second potato using %s", lerr, hs.keyFile)
		case lerr != nil:
			return nil, lerr
		default:
			hs.lock = l
			defer func() {
				if err != nil {
					l.Release()
				}
			}()
		}
	}

	// Under the lock, so an adoption can't move the identity meanwhile.
	if o.createOnly {
		_, err := os.Lstat(shareDir(o.share))
		switch {
		case err == nil:
			return nil, &codedError{Code: "share-exists", Msg: fmt.Sprintf("share %q already exists: select it or choose a new name", o.share)}
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	defaultIdentity := isDefaultKeyFile(hs.keyFile)
	// -key-file into a share's folder is that share, for an adoption too.
	clearMarker, err := checkAdoption(defaultIdentity, cmp.Or(o.share, shareOf(hs.keyFile)), o.mode == keysNew)
	if err != nil {
		return nil, err
	}

	hs.store, err = access.Load(hs.friendsPath, o.open, writeFileAtomic)
	if err != nil {
		return nil, err
	}

	var prev serviceRecord
	havePrev := false
	if hs.recordPath != "" {
		prev, err = readRecord(hs.recordPath)
		switch {
		case err == nil:
			havePrev = true
		case errors.Is(err, os.ErrNotExist):
		default:
			return nil, err
		}
	}
	// Nothing says what to share: no -app and no ports. potato serves any
	// app, so it doesn't guess. An identity with a record repeats it. The
	// only other identity that starts is the default one from before
	// records existed: it keeps the ports plain `potato host` always shared
	// then. A new identity, a saved share without a record, or a -key-file
	// one (which never has a record) asks.
	unset := o.app == "" && !o.set["tcp"] && !o.set["udp"]
	legacyReplay := unset && legacy && havePrev
	if unset && !havePrev && (!legacy || o.mode == keysNew || !identityExists(hs.keyFile)) {
		return nil, errNoService
	}
	// A named share repeats its saved service; flags change parts of it.
	// The legacy record is only compared when flags are given: they say it
	// all.
	replay := havePrev && !legacy || legacyReplay
	binding := false
	if replay && o.app != "" && o.app != prev.App {
		if prev.App != appCustom || o.app == appCustom {
			return nil, &codedError{Code: "app-change", Msg: fmt.Sprintf(
				"share %q shares %s, not %s. Use another -share name for %s: it gets its own invite and guest list",
				o.share, prev.App, o.app, o.app)}
		}
		// A custom share may be bound to an app once; the audience check
		// below still guards a new target or added ports.
		binding = true
	}
	hs.rec, err = o.requested(prev, replay)
	if err != nil {
		return nil, err
	}
	hs.fikaDefaults = !replay && o.app == "" && !o.set["tcp"] && !o.set["udp"]
	if p, ok := apps.Lookup(hs.rec.App); ok {
		hs.profile = &p
	}
	switch {
	case o.share != "":
		hs.tag = hs.rec.App
	case o.app != "" || o.set["tcp"] || o.set["udp"]:
		// Ports given by hand: a friend's potato shows plain addresses
		// instead of guessing (untagged TCP invites go to the SPT
		// launcher). Plain `potato host` sharing the old defaults stays
		// untagged: its invites, from before tags, mean those ports.
		hs.tag = appCustom
	case legacyReplay && !hs.rec.invitePorts().equal(defaultRecord().invitePorts()):
		// The default identity repeating ports it was given by hand. Its
		// target isn't in the invite, so another one keeps it untagged.
		hs.tag = appCustom
	}
	if hs.recordPath != "" {
		// In open mode, whoever holds the current invite is audience too;
		// nobody does yet for a brand-new identity or after -new.
		k := hs.keyFile
		existingInvite := o.mode != keysNew && (fileExists(k) || fileExists(backupPath(k)) || fileExists(stagingPath(k)))
		a := audience{guests: approvedCount(hs.store), open: o.open && existingInvite}
		baseline := legacy && !havePrev && hs.rec.equal(defaultRecord())
		if !baseline {
			d := newAudienceDetails(o.share, hs.keyFile, prev, havePrev, hs.rec, o.open, a.open, hs.store)
			if err := checkAudience(prev, havePrev, hs.rec, a, o, d); err != nil {
				return nil, err
			}
		}
	}

	if hs.keyFile != "" {
		if hs.keys, err = loadOrCreateKeys(hs.keyFile, o.mode); err != nil {
			return nil, err
		}
		if clearMarker {
			clearAdoptedMarker()
		}
	}

	if hs.recordPath != "" {
		// Keep the ports of the last invite the host was shown until a new
		// one is, so a start that fails after this point still reminds the
		// host next time, and returning to the old ports needs no reminder.
		if havePrev {
			shown := prev.LastInvite
			if shown == nil {
				shown = prev.invitePorts()
			}
			if !shown.equal(hs.rec.invitePorts()) {
				hs.rec.LastInvite = shown
			}
		}
		if !havePrev || !prev.equal(hs.rec) || !prev.LastInvite.equal(hs.rec.LastInvite) {
			if err := saveRecord(hs.recordPath, hs.rec); err != nil {
				return nil, fmt.Errorf("saving what this host shares to %s: %w. Nothing was shared", hs.recordPath, err)
			}
			if !havePrev && legacy {
				log.Printf("recorded what this host shares (%s on %v) in %s; later starts that reach approved friends with more will ask first", hs.rec.portList(), hs.rec.Target, hs.recordPath)
			}
			if binding {
				log.Printf("share %q now shares %s: %s on %v", o.share, hs.profile.Name, hs.rec.portList(), hs.rec.Target)
			}
		}
	}
	return hs, nil
}

// InviteShown records that the host has seen the current invite, clearing
// the reminder to resend it.
func (h *hostSetup) InviteShown() {
	if h.recordPath == "" || h.rec.LastInvite == nil {
		return
	}
	r := h.rec
	r.LastInvite = nil
	if err := saveRecord(h.recordPath, r); err != nil {
		log.Printf("warning: couldn't update %s (%v); the next start repeats the reminder to resend the invite", h.recordPath, err)
		return
	}
	h.rec = r
}

// requested is the service this start asks for. With replay, the saved
// record supplies whatever the flags don't set.
//
// For a named app, ports the flags don't give come from the saved record
// (a restart) or from the app's profile (its first start, or a custom share
// now bound to it); given ports replace the profile's one for one. For
// custom ports, a protocol the flags leave out shares nothing, except that
// with no ports given at all the long-standing defaults (Fika's) apply.
func (o hostOpts) requested(prev serviceRecord, replay bool) (serviceRecord, error) {
	app := appCustom
	if replay {
		app = prev.App
	}
	if o.app != "" {
		app = o.app
	}
	profile, named := apps.Lookup(app)
	// A share repeats its recorded ports. That includes a custom share
	// being bound to an app, when its ports fit the app's: binding names
	// the service already shared, it doesn't move it to the app's defaults.
	fromPrev := replay && (prev.App == app ||
		named && prev.App == appCustom && profile.Fits(prev.ports("tcp"), prev.ports("udp")))
	if named && o.set["backend"] {
		return serviceRecord{}, fmt.Errorf("-backend is for your own ports; %s's main port comes from its profile", profile.Name)
	}
	if o.app == appCustom && !fromPrev && !o.set["tcp"] && !o.set["udp"] {
		return serviceRecord{}, errors.New("-app custom shares the ports you give: add -tcp and/or -udp")
	}

	var tcp, udp []uint16
	var target netip.Addr
	var err error
	switch {
	case fromPrev:
		tcp, udp = prev.ports("tcp"), prev.ports("udp")
	case named:
		tcp, udp = profile.Ports("tcp"), profile.Ports("udp")
	case !o.set["tcp"] && !o.set["udp"]:
		// Plain `potato host`: the defaults it has always had.
		if tcp, err = invite.ParsePorts(defaultTCP); err != nil {
			return serviceRecord{}, err
		}
		if udp, err = invite.ParsePorts(defaultUDP); err != nil {
			return serviceRecord{}, err
		}
	}
	for _, pf := range []struct {
		proto, flag string
		list        *[]uint16
	}{{"tcp", o.tcp, &tcp}, {"udp", o.udp, &udp}} {
		if !o.set[pf.proto] {
			if !fromPrev && !named && (o.set["tcp"] || o.set["udp"]) {
				// Before this version a left-out protocol shared Fika's
				// default port; say so, since the invite changes.
				log.Printf("not sharing any %s ports: only -%s was given (add -%s to share %s too)",
					strings.ToUpper(pf.proto), other(pf.proto), pf.proto, strings.ToUpper(pf.proto))
			}
			continue
		}
		if *pf.list, err = invite.ParsePorts(pf.flag); err != nil {
			return serviceRecord{}, err
		}
		if named {
			if err := profile.CheckOverride(pf.proto, *pf.list); err != nil {
				return serviceRecord{}, err
			}
		}
	}
	if replay && !o.set["target"] {
		target = prev.Target
	} else if target, err = netip.ParseAddr(o.target); err != nil {
		return serviceRecord{}, fmt.Errorf("-target: %w", err)
	}
	if err := checkTarget(target); err != nil {
		return serviceRecord{}, err
	}
	if len(tcp) == 0 && len(udp) == 0 {
		return serviceRecord{}, errors.New("nothing to share: -tcp and -udp are both empty")
	}
	var backend uint16
	if named {
		// The profile names the main endpoint; the invite carries it only
		// for older friends, who use it for the SPT launcher.
		if port, ok := profile.PrimaryIn(tcp, udp); ok && profile.PrimaryEndpoint().Proto == "tcp" {
			backend = port
		}
	} else {
		backendFlag := o.backend
		if !o.set["backend"] && replay && slices.Contains(tcp, prev.backend()) {
			backendFlag = uint(prev.backend())
		}
		if backend, err = pickBackend(backendFlag, tcp); err != nil {
			return serviceRecord{}, err
		}
	}
	return newRecord(app, target, tcp, udp, backend), nil
}

func other(proto string) string {
	if proto == "tcp" {
		return "udp"
	}
	return "tcp"
}

// audience is who a share already reaches: approved friends, and in open
// mode anyone holding the current invite.
type audience struct {
	guests int
	open   bool
}

func (a audience) empty() bool { return a.guests == 0 && !a.open }

func (a audience) String() string {
	friends := fmt.Sprintf("%d approved friends", a.guests)
	if a.guests == 1 {
		friends = "1 approved friend"
	}
	switch {
	case a.open && a.guests > 0:
		return friends + " and anyone with the invite (open mode)"
	case a.open:
		return "anyone with the invite (open mode)"
	}
	return friends
}

// checkAudience refuses to reach an existing audience with something new
// unless the host says so: a bare -keep-guests, or -keep-guests=<digest>
// naming exactly the change and audience d describes.
func checkAudience(prev serviceRecord, havePrev bool, next serviceRecord, a audience, o hostOpts, d audienceDetails) error {
	elsewhere := "or use `-share <name>` for a separate identity and guest list"
	if o.share != "" {
		elsewhere = "or use a different -share name for a separate identity and guest list"
	}
	if a.empty() {
		return nil
	}
	var change string
	if !havePrev {
		change = fmt.Sprintf("there's no record of what this host shared before, and %s would reach %s on %v", a, next.portList(), next.Target)
	} else {
		c := compareRecords(prev, next)
		// Not a protocol the share had dropped: friends couldn't reach it.
		sameProtos := (len(next.ports("tcp")) == 0 || len(prev.ports("tcp")) > 0) &&
			(len(next.ports("udp")) == 0 || len(prev.ports("udp")) > 0)
		if p, ok := apps.Lookup(next.App); ok && prev.App == next.App && sameProtos && p.Fits(next.ports("tcp"), next.ports("udp")) {
			// The same app on new ports is the same service: its friends
			// keep access (they need the new invite).
			c.added = nil
		}
		if !c.any() {
			return nil
		}
		change = fmt.Sprintf("this start would %s, and %s would reach it", c, a)
	}
	digest := d.digest()
	d.Digest = digest
	proceed := "Add -keep-guests to keep them"
	if !havePrev {
		proceed = "Add -keep-guests to share that with them"
	}
	switch {
	case o.keepDigest == digest:
		log.Printf("keeping access, as confirmed: %s", change)
		return nil
	case o.keepDigest != "":
		return &codedError{Code: "audience-change", Details: &d, Msg: fmt.Sprintf(
			"-keep-guests=%s doesn't match this start: the share, the service or who it reaches has changed since that refusal. Now %s. To confirm this instead, add -keep-guests=%s, %s",
			o.keepDigest, change, digest, elsewhere)}
	case o.keepGuests:
		log.Printf("keeping access, as asked: %s", change)
		return nil
	}
	return &codedError{Code: "audience-change", Details: &d, Msg: fmt.Sprintf(
		"%s. %s (-keep-guests=%s confirms exactly this change), %s",
		change, proceed, digest, elsewhere)}
}

// shareInfo is one row of `potato shares`, and of its JSON form.
type shareInfo = lists.Share

type shareRecordInfo = stream.Service

// sharesList is `potato shares -json`.
type sharesList = lists.Shares

// listShares reads every saved share and whether it is running. It only
// reads: no keys are repaired and nothing is created.
func listShares() ([]shareInfo, error) {
	if configDir() == "" {
		return nil, errors.New("no config folder found")
	}
	type row struct {
		name, lock, dir string
		def             bool
	}
	var rows []row
	// A default identity left only in its backup is listed too: plain
	// `potato host` offers -restore for it.
	if identityExists(defaultKeyFile()) || fileExists(filepath.Join(configDir(), "share.json")) {
		rows = append(rows, row{"", legacyLockPath(), configDir(), true})
	}
	ents, err := os.ReadDir(sharesDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range ents {
		if e.IsDir() && checkShareName(e.Name()) == nil {
			rows = append(rows, row{e.Name(), shareLockPath(e.Name()), shareDir(e.Name()), false})
		}
	}
	infos := []shareInfo{}
	for _, r := range rows {
		info := shareInfo{
			Name: r.name, Default: r.def, Status: "stopped",
			KeyFile:     filepath.Join(r.dir, "host-key.json"),
			FriendsFile: filepath.Join(r.dir, "friends.json"),
			RecordFile:  filepath.Join(r.dir, "share.json"),
		}
		if busy, err := isLocked(r.lock); err != nil {
			info.Status = "unknown"
		} else if busy {
			info.Status = "running"
		}
		if rec, err := readRecord(info.RecordFile); err == nil {
			info.Record = &shareRecordInfo{App: rec.App, Target: rec.Target.String(), Ports: rec.Ports, Primary: rec.Primary}
		} else if !errors.Is(err, os.ErrNotExist) {
			info.RecordError = cmp.Or(errorCode(err), "error")
		}
		if st, err := access.Load(info.FriendsFile, false, func(string, []byte) error { return errors.New("read only") }); err == nil {
			n := approvedCount(st)
			info.Friends = &n
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// runSharesCmd lists saved shares and whether each is running.
func runSharesCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("shares", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the list as JSON, for programs")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("shares: unexpected argument %q", fs.Arg(0))
	}
	infos, err := listShares()
	if err != nil {
		return fmt.Errorf("shares: %w", err)
	}
	if *asJSON {
		return writeJSON(out, sharesList{Schema: listSchema, Shares: infos, Adoption: pendingAdoption(), Adopted: adoptedTo()})
	}
	if note := adoptionNote(); note != "" {
		defer fmt.Fprintln(out, note)
	}
	if len(infos) == 0 {
		fmt.Fprintln(out, "No saved shares. `potato host -share <name> -app <id>` (or -tcp/-udp) creates one.")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATUS\tAPP\tTARGET\tPORTS\tFRIENDS")
	for _, i := range infos {
		name := cmp.Or(i.Name, "(default)")
		app, target, ports := "-", "-", "(not recorded yet)"
		if i.Record != nil {
			rec := serviceRecord{Ports: i.Record.Ports}
			app, target, ports = i.Record.App, i.Record.Target, rec.portList()
		} else if i.RecordError != "" {
			ports = "(record unreadable: " + i.RecordError + ")"
		}
		friends := "?"
		if i.Friends != nil {
			friends = fmt.Sprint(*i.Friends)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", name, i.Status, app, target, ports, friends)
	}
	return tw.Flush()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return p != "" && err == nil
}

// runShareCmd handles `potato share remove` and `potato share adopt`.
func runShareCmd(args []string, in io.Reader, out io.Writer) error {
	const usage = "usage: potato share remove [-confirm name] <name>\n       potato share adopt <name>"
	if len(args) > 0 && args[0] == "adopt" {
		fs := flag.NewFlagSet("share adopt", flag.ExitOnError)
		fs.Parse(args[1:])
		if fs.NArg() != 1 {
			return errors.New("usage: potato share adopt <name>")
		}
		return runShareAdopt(fs.Arg(0), out)
	}
	if len(args) == 0 || args[0] != "remove" {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("share remove", flag.ExitOnError)
	confirm := fs.String("confirm", "", "the share's name again, to remove it without a prompt")
	fs.Parse(args[1:])
	if fs.NArg() != 1 {
		return errors.New("usage: potato share remove [-confirm name] <name>")
	}
	return removeShare(fs.Arg(0), *confirm, in, out)
}

// removeShare deletes a stopped share: its identity (old invites stop
// working for good), guest list and record. It holds the share's lock
// throughout, so the share can't start meanwhile.
func removeShare(name, confirm string, in io.Reader, out io.Writer) error {
	if err := checkShareName(name); err != nil {
		return err
	}
	if configDir() == "" {
		return errors.New("share remove: no config folder found")
	}
	dir := shareDir(name)
	exists := func() error {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("there's no share %q; `potato shares` lists them", name)
		} else if err != nil {
			return err
		}
		return nil
	}
	busy := &codedError{Code: "share-busy", Msg: fmt.Sprintf("share %q is running; stop its potato host first", name)}
	// Check before prompting (and before creating a lock file for a
	// mistyped name), then again under the lock: the prompt doesn't hold
	// it, so the share isn't reported running while the user types.
	if err := exists(); err != nil {
		return err
	}
	if running, _ := isLocked(shareLockPath(name)); running {
		return busy
	}
	if confirm == "" {
		fmt.Fprintf(out, "Removing share %q deletes its identity and guest list: its invites stop working for good.\nType the share's name to confirm: ", name)
		line, _ := bufio.NewReader(in).ReadString('\n')
		confirm = strings.TrimSpace(line)
	}
	if confirm != name {
		return fmt.Errorf("share %q not removed: the confirmation didn't match", name)
	}
	l, err := takeLock(shareLockPath(name), fmt.Sprintf("share %q", name))
	if errorCode(err) == "share-busy" {
		return busy
	}
	if err != nil {
		return err
	}
	defer l.Release()
	if err := exists(); err != nil {
		return err
	}
	if _, err := checkAdoption(false, name, false); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("removing %s: %w", dir, err)
	}
	fmt.Fprintf(out, "Removed share %q.\n", name)
	return nil
}
