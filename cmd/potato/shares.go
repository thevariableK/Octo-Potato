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

	"github.com/thevariableK/literate-octo-potato/internal/access"
	"github.com/thevariableK/literate-octo-potato/internal/invite"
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

func samePath(a, b string) bool {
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
	if configDir() == "" || filepath.Base(path) != "host-key.json" {
		return ""
	}
	dir := filepath.Dir(path)
	if !samePath(filepath.Dir(dir), sharesDir()) {
		return ""
	}
	return filepath.Base(dir)
}

// hostOpts is what `potato host` was asked to do.
type hostOpts struct {
	tcp, udp, target string
	backend          uint
	set              map[string]bool // flags given on the command line
	keyFile, friends string
	share            string
	open, keepGuests bool
	mode             keyMode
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
	// resend is set when the ports changed since the last start: old
	// invites carry the earlier ones.
	resend bool
}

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

// prepareHost takes the identity's lock, loads its guest list and service
// record, decides whether the requested service may be shared with the
// existing audience, loads the keys and records the service. Nothing is
// shared yet; on error nothing stays locked.
func prepareHost(o hostOpts) (_ *hostSetup, err error) {
	if o.set == nil {
		o.set = map[string]bool{}
	}
	hs := &hostSetup{share: o.share}
	var recordPath, lockPath, who string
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
		recordPath = filepath.Join(dir, "share.json")
		lockPath = shareLockPath(o.share)
		who = fmt.Sprintf("share %q", o.share)
	default:
		hs.keyFile = o.keyFile
		hs.friendsPath = cmp.Or(o.friends, access.DefaultPath(o.keyFile))
		switch {
		case isDefaultKeyFile(o.keyFile) && !o.set["friends"]:
			legacy = true
			recordPath = filepath.Join(filepath.Dir(o.keyFile), "share.json")
			lockPath = legacyLockPath()
			who = "the default host identity"
		case o.keyFile != "":
			lockPath = o.keyFile + ".lock"
			who = o.keyFile
		}
		if o.keepGuests && recordPath == "" {
			return nil, errors.New("host: -keep-guests applies to saved shares; with -key-file or -friends you manage the guest list yourself")
		}
	}

	if lockPath != "" {
		l, lerr := tryLock(lockPath)
		if errors.Is(lerr, errLocked) {
			return nil, &codedError{Code: "share-busy", Msg: fmt.Sprintf("another potato host is already running %s; stop it first", who)}
		}
		if lerr != nil {
			return nil, fmt.Errorf("locking %s: %w", lockPath, lerr)
		}
		hs.lock = l
		defer func() {
			if err != nil {
				l.Release()
			}
		}()
	}

	hs.store, err = access.Load(hs.friendsPath, o.open, writeFileAtomic)
	if err != nil {
		return nil, err
	}

	var prev serviceRecord
	havePrev := false
	if recordPath != "" {
		prev, err = readRecord(recordPath)
		switch {
		case err == nil:
			havePrev = true
		case errors.Is(err, os.ErrNotExist):
		default:
			return nil, err
		}
	}
	// A named share repeats its saved service; flags change parts of it.
	// The legacy record is only compared: flags always say it all.
	hs.rec, err = o.requested(prev, havePrev && !legacy)
	if err != nil {
		return nil, err
	}
	if recordPath != "" {
		guests := approvedCount(hs.store)
		baseline := legacy && !havePrev && !o.set["tcp"] && !o.set["udp"] && hs.rec.Target.IsLoopback()
		if !baseline {
			if err := checkAudience(prev, havePrev, hs.rec, guests, o.open, o.keepGuests, o.share); err != nil {
				return nil, err
			}
		}
	}

	if hs.keyFile != "" {
		if hs.keys, err = loadOrCreateKeys(hs.keyFile, o.mode); err != nil {
			return nil, err
		}
	}

	if recordPath != "" && !(havePrev && prev.equal(hs.rec)) {
		if err := saveRecord(recordPath, hs.rec); err != nil {
			return nil, fmt.Errorf("saving what this host shares to %s: %w. Nothing was shared", recordPath, err)
		}
		if !havePrev && legacy {
			log.Printf("recorded what this host shares (%s on %v) in %s; later starts that reach approved friends with more will ask first", hs.rec.portList(), hs.rec.Target, recordPath)
		}
	}
	hs.resend = havePrev && portsChanged(prev, hs.rec)
	return hs, nil
}

// requested is the service this start asks for. With replay, the saved
// record supplies whatever the flags don't set.
func (o hostOpts) requested(prev serviceRecord, replay bool) (serviceRecord, error) {
	var (
		tcp, udp []uint16
		target   netip.Addr
		err      error
	)
	if replay {
		tcp, udp, target = prev.ports("tcp"), prev.ports("udp"), prev.Target
	}
	if !replay || o.set["tcp"] {
		if tcp, err = invite.ParsePorts(o.tcp); err != nil {
			return serviceRecord{}, err
		}
	}
	if !replay || o.set["udp"] {
		if udp, err = invite.ParsePorts(o.udp); err != nil {
			return serviceRecord{}, err
		}
	}
	if !replay || o.set["target"] {
		if target, err = netip.ParseAddr(o.target); err != nil {
			return serviceRecord{}, fmt.Errorf("-target: %w", err)
		}
	}
	if err := checkTarget(target); err != nil {
		return serviceRecord{}, err
	}
	if len(tcp) == 0 && len(udp) == 0 {
		return serviceRecord{}, errors.New("nothing to share: -tcp and -udp are both empty")
	}
	backendFlag := o.backend
	if !o.set["backend"] && replay && slices.Contains(tcp, prev.backend()) {
		backendFlag = uint(prev.backend())
	}
	backend, err := pickBackend(backendFlag, tcp)
	if err != nil {
		return serviceRecord{}, err
	}
	app := appCustom
	if replay {
		app = prev.App
	}
	return newRecord(app, target, tcp, udp, backend), nil
}

// checkAudience refuses to reach an existing audience with something new
// unless the host says so (-keep-guests). The audience is the approved
// friends, or anyone with the invite in open mode.
func checkAudience(prev serviceRecord, havePrev bool, next serviceRecord, guests int, open, keep bool, share string) error {
	elsewhere := "or use `-share <name>` for a separate identity and guest list"
	if share != "" {
		elsewhere = "or use a different -share name for a separate identity and guest list"
	}
	audience := fmt.Sprintf("%d approved friends", guests)
	if open {
		audience = "anyone with the invite (open mode)"
		if guests > 0 {
			audience = fmt.Sprintf("%d approved friends and anyone with the invite (open mode)", guests)
		}
	}
	if !havePrev {
		if guests == 0 || keep {
			return nil
		}
		return &codedError{Code: "audience-change", Msg: fmt.Sprintf(
			"there's no record of what this host shared before, and %s would reach %s on %v. Add -keep-guests to share that with them, %s",
			audience, next.portList(), next.Target, elsewhere)}
	}
	c := compareRecords(prev, next)
	if !c.any() || (guests == 0 && !open) {
		return nil
	}
	if keep {
		log.Printf("keeping %s for the changed share: %s", audience, c)
		return nil
	}
	return &codedError{Code: "audience-change", Msg: fmt.Sprintf(
		"this start would %s, and %s would reach it. Add -keep-guests to keep them, %s",
		c, audience, elsewhere)}
}

// runSharesCmd lists saved shares and whether each is running. It only
// reads: no keys are repaired and nothing is created.
func runSharesCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("shares", flag.ExitOnError)
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("shares: unexpected argument %q", fs.Arg(0))
	}
	if configDir() == "" {
		return errors.New("shares: no config folder found")
	}
	type row struct{ name, lock, dir string }
	var rows []row
	if fileExists(defaultKeyFile()) || fileExists(filepath.Join(configDir(), "share.json")) {
		rows = append(rows, row{"(default)", legacyLockPath(), configDir()})
	}
	ents, err := os.ReadDir(sharesDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range ents {
		if e.IsDir() && checkShareName(e.Name()) == nil {
			rows = append(rows, row{e.Name(), shareLockPath(e.Name()), shareDir(e.Name())})
		}
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "No saved shares. `potato host -share <name>` creates one.")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATUS\tAPP\tTARGET\tPORTS\tFRIENDS")
	for _, r := range rows {
		status := "stopped"
		if busy, err := isLocked(r.lock); err != nil {
			status = "unknown"
		} else if busy {
			status = "running"
		}
		app, target, ports := "-", "-", "(not recorded yet)"
		if rec, err := readRecord(filepath.Join(r.dir, "share.json")); err == nil {
			app, target, ports = rec.App, rec.Target.String(), rec.portList()
		} else if !errors.Is(err, os.ErrNotExist) {
			ports = "(record unreadable: " + cmp.Or(errorCode(err), "error") + ")"
		}
		friends := "?"
		fp := filepath.Join(r.dir, "friends.json")
		if st, err := access.Load(fp, false, func(string, []byte) error { return errors.New("read only") }); err == nil {
			friends = fmt.Sprint(approvedCount(st))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.name, status, app, target, ports, friends)
	}
	return tw.Flush()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return p != "" && err == nil
}

// runShareCmd handles `potato share remove`.
func runShareCmd(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] != "remove" {
		return errors.New("usage: potato share remove [-confirm name] <name>")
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
	l, err := tryLock(shareLockPath(name))
	if errors.Is(err, errLocked) {
		return &codedError{Code: "share-busy", Msg: fmt.Sprintf("share %q is running; stop its potato host first", name)}
	}
	if err != nil {
		return err
	}
	defer l.Release()
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("there's no share %q; `potato shares` lists them", name)
	} else if err != nil {
		return err
	}
	if confirm == "" {
		fmt.Fprintf(out, "Removing share %q deletes its identity and guest list: its invites stop working for good.\nType the share's name to confirm: ", name)
		line, _ := bufio.NewReader(in).ReadString('\n')
		confirm = strings.TrimSpace(line)
	}
	if confirm != name {
		return fmt.Errorf("share %q not removed: the confirmation didn't match", name)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("removing %s: %w", dir, err)
	}
	fmt.Fprintf(out, "Removed share %q.\n", name)
	return nil
}
