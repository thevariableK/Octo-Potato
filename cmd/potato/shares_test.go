package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
)

// useConfigDir points potato's config folder at a fresh temp folder.
func useConfigDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("APPDATA", d)         // Windows
	t.Setenv("XDG_CONFIG_HOME", d) // Linux
	t.Setenv("HOME", d)            // macOS: ~/Library/Application Support
	if configDir() == "" || !strings.HasPrefix(configDir(), d) {
		t.Skipf("can't redirect the config folder here (%q)", configDir())
	}
	return configDir()
}

// shareOpts is `potato host -share name` plus the given flags.
// ports is what a new share's first start says it shares: potato doesn't
// guess.
func ports() map[string]string { return map[string]string{"tcp": "6969", "udp": "25565"} }

func shareOpts(name string, flags map[string]string) hostOpts {
	o := hostOpts{target: "127.0.0.1", share: name, set: map[string]bool{}}
	if name == "" {
		o.keyFile = defaultKeyFile()
	}
	for k, v := range flags {
		o.set[k] = true
		switch k {
		case "tcp":
			o.tcp = v
		case "udp":
			o.udp = v
		case "target":
			o.target = v
		case "key-file":
			o.keyFile = v
		case "friends":
			o.friends = v
		case "app":
			o.app = v
		case "backend":
			n, _ := strconv.Atoi(v)
			o.backend = uint(n)
		}
	}
	return o
}

// oldDefaultIdentity makes the default host identity as a potato from
// before service records did: plain `potato host` then goes on sharing
// the ports it always shared.
func oldDefaultIdentity(t *testing.T) {
	t.Helper()
	if _, err := loadOrCreateKeys(defaultKeyFile(), keysLoad); err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, o hostOpts) *hostSetup {
	t.Helper()
	hs, err := prepareHost(o)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// addGuest approves a new friend on a running host.
func addGuest(t *testing.T, hs *hostSetup) {
	t.Helper()
	k := key.NewNode().Public()
	hs.store.Allow(k)
	if _, err := hs.store.Approve(access.ID(k), ""); err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if got := errorCode(err); got != code {
		t.Fatalf("err = %v (code %q), want code %q", err, got, code)
	}
}

func TestShareNames(t *testing.T) {
	for _, ok := range []string{"a", "fika", "my-game_2", "0", "com", "com10", "lpt", strings.Repeat("a", 32)} {
		if err := checkShareName(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Fika", "-a", "_a", "a.b", "a/b", `a\b`, "..", "con", "nul", "com1", "lpt9", "a b", strings.Repeat("a", 33)} {
		if err := checkShareName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestLockIsExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "locks", "x.lock")
	if busy, err := isLocked(p); err != nil || busy {
		t.Fatalf("missing lock: busy=%v err=%v", busy, err)
	}
	l, err := tryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tryLock(p); !errors.Is(err, errLocked) {
		t.Fatalf("second lock: %v", err)
	}
	if busy, _ := isLocked(p); !busy {
		t.Error("isLocked doesn't see the held lock")
	}
	l.Release()
	l.Release()
	if busy, _ := isLocked(p); busy {
		t.Error("lock still held after Release")
	}
	l2, err := tryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	l2.Release()
}

func TestNamedShareRestartsSavedSettings(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", map[string]string{"tcp": "7777", "udp": "7778,7779", "target": "127.0.0.2"}))
	id := hs.keys.Node.Public()
	hs.Release()

	hs = start(t, shareOpts("game", nil))
	defer hs.Release()
	if got := hs.rec.portList(); got != "tcp 7777, udp 7778, udp 7779" {
		t.Errorf("ports = %s", got)
	}
	if hs.rec.Target.String() != "127.0.0.2" || hs.rec.backend() != 7777 || hs.rec.App != appCustom {
		t.Errorf("record = %+v", hs.rec)
	}
	if hs.keys.Node.Public() != id {
		t.Error("identity changed across restarts")
	}
	if hs.resend() {
		t.Error("asked to resend an unchanged invite")
	}
}

func TestSharesAreIndependent(t *testing.T) {
	useConfigDir(t)
	a := start(t, shareOpts("a", ports()))
	defer a.Release()
	b := start(t, shareOpts("b", ports())) // runs alongside a
	defer b.Release()
	if a.keys.Node.Public() == b.keys.Node.Public() {
		t.Error("two shares got the same identity")
	}
	addGuest(t, a)
	if approvedCount(b.store) != 0 {
		t.Error("an approval on one share reached the other")
	}
	if a.friendsPath == b.friendsPath || a.keyFile == defaultKeyFile() {
		t.Errorf("paths: %s %s %s", a.friendsPath, b.friendsPath, a.keyFile)
	}
}

func TestConcurrentStartRefused(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("game", ports()))
	_, err := prepareHost(shareOpts("game", nil))
	wantCode(t, err, "share-busy")
	legacy := start(t, shareOpts("", nil)) // a different identity isn't affected
	_, err = prepareHost(shareOpts("", nil))
	wantCode(t, err, "share-busy")
	legacy.Release()
	hs.Release()
	start(t, shareOpts("game", nil)).Release()
}

func TestAudienceChanges(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", map[string]string{"tcp": "7777", "udp": "7778"}))
	addGuest(t, hs)
	hs.Release()

	for name, flags := range map[string]map[string]string{
		"target only":   {"target": "192.168.1.20"},
		"protocol only": {"tcp": "7777,8080"},
		"new udp port":  {"udp": "7778,7779"},
	} {
		_, err := prepareHost(shareOpts("game", flags))
		wantCode(t, err, "audience-change")
		if !strings.Contains(err.Error(), "-keep-guests") {
			t.Errorf("%s: error doesn't say how to proceed: %v", name, err)
		}
	}
	rec, _ := readRecord(filepath.Join(shareDir("game"), "share.json"))
	if rec.portList() != "tcp 7777, udp 7778" || rec.Target.String() != "127.0.0.1" {
		t.Fatalf("a refused start changed the record: %+v", rec)
	}

	// Narrowing needs no decision, but the invite should be resent.
	hs = start(t, shareOpts("game", map[string]string{"udp": ""}))
	if !hs.resend() || hs.rec.portList() != "tcp 7777" {
		t.Errorf("narrowed: resend=%v ports=%s", hs.resend(), hs.rec.portList())
	}
	hs.Release()

	o := shareOpts("game", map[string]string{"udp": "7778", "target": "192.168.1.20"})
	o.keepGuests = true
	hs = start(t, o)
	hs.Release()
	rec, _ = readRecord(filepath.Join(shareDir("game"), "share.json"))
	if rec.portList() != "tcp 7777, udp 7778" || rec.Target.String() != "192.168.1.20" {
		t.Errorf("-keep-guests didn't record the change: %+v", rec)
	}
}

func TestOpenShareNeedsDecisionWithoutGuests(t *testing.T) {
	useConfigDir(t)
	start(t, shareOpts("lan", ports())).Release()
	o := shareOpts("lan", map[string]string{"target": "10.0.0.9"})
	start(t, o).Release() // no guests, not open: nobody to protect
	o = shareOpts("lan", map[string]string{"target": "10.0.0.8"})
	o.open = true
	_, err := prepareHost(o)
	wantCode(t, err, "audience-change")
}

func TestLegacyFirstUpgrade(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	// A host from before records existed, with an approved friend.
	hs := start(t, shareOpts("", nil))
	addGuest(t, hs)
	id := hs.keys.Node.Public()
	hs.Release()
	rec := filepath.Join(configDir(), "share.json")
	os.Remove(rec)

	// Manual ports on an unrecorded identity with guests: ask first.
	_, err := prepareHost(shareOpts("", map[string]string{"tcp": "7777"}))
	wantCode(t, err, "audience-change")
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Fatal("a refused start wrote a record")
	}

	// The plain default is recorded as the baseline and goes ahead.
	hs = start(t, shareOpts("", nil))
	if hs.keys.Node.Public() != id || approvedCount(hs.store) != 1 {
		t.Error("upgrade lost the identity or guest list")
	}
	hs.Release()
	r, err := readRecord(rec)
	if err != nil || r.portList() != "tcp 6969, udp 25565" {
		t.Fatalf("baseline = %+v, %v", r, err)
	}

	// The legacy record is compared, never replayed: flags state it all.
	_, err = prepareHost(shareOpts("", map[string]string{"tcp": "7777"}))
	wantCode(t, err, "audience-change")
	o := shareOpts("", map[string]string{"tcp": "7777", "udp": "25565"})
	o.keepGuests = true
	start(t, o).Release()
	hs = start(t, shareOpts("", map[string]string{"tcp": "", "udp": "25565"}))
	if hs.rec.portList() != "udp 25565" {
		t.Errorf("legacy start replayed the record: %s", hs.rec.portList())
	}
	hs.Release()
}

func TestBadRecords(t *testing.T) {
	useConfigDir(t)
	start(t, shareOpts("game", ports())).Release()
	p := filepath.Join(shareDir("game"), "share.json")
	for body, code := range map[string]string{
		`{"version": 1, "app": "custom", "target": "127.0.0.1", "ports": [`:                                                                      "record-invalid",
		`{"version": 1, "app": "custom", "target": "127.0.0.1", "ports": []}`:                                                                    "record-invalid",
		`{"version": 1, "app": "custom", "target": "0.0.0.0", "ports": [{"proto": "tcp", "port": 1}]}`:                                           "record-invalid",
		`{"version": 1, "app": "custom", "target": "127.0.0.1", "ports": [{"proto": "sctp", "port": 1}]}`:                                        "record-invalid",
		`{"version": 2, "app": "custom", "target": "127.0.0.1", "ports": [{"proto": "tcp", "port": 1}]}`:                                         "record-too-new",
		`{"version": 1, "app": "custom", "target": "127.0.0.1", "ports": [{"proto": "udp", "port": 1}], "primary": {"proto": "udp", "port": 1}}`: "record-invalid",
	} {
		os.WriteFile(p, []byte(body), 0o600)
		_, err := prepareHost(shareOpts("game", nil))
		wantCode(t, err, code)
		if b, _ := os.ReadFile(p); string(b) != body {
			t.Errorf("%s: record was rewritten", code)
		}
	}
	// The lock was released on each failure, and deleting the record lets
	// the share record itself again.
	os.Remove(p)
	start(t, shareOpts("game", map[string]string{"tcp": "1"})).Release()
}

func TestFailedRecordWriteSharesNothing(t *testing.T) {
	useConfigDir(t)
	start(t, shareOpts("game", ports())).Release()
	p := filepath.Join(shareDir("game"), "share.json")
	before, _ := os.ReadFile(p)

	old := saveRecord
	saveRecord = func(string, serviceRecord) error { return errors.New("disk full") }
	_, err := prepareHost(shareOpts("game", map[string]string{"udp": ""}))
	saveRecord = old
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(before, after) {
		t.Error("the previous record isn't authoritative after a failed write")
	}
	hs := start(t, shareOpts("game", nil))
	defer hs.Release()
	if hs.rec.portList() != "tcp 6969, udp 25565" {
		t.Errorf("record after failed write: %s", hs.rec.portList())
	}
}

func TestShareFlagConflicts(t *testing.T) {
	useConfigDir(t)
	for _, f := range []string{"key-file", "friends"} {
		if _, err := prepareHost(shareOpts("game", map[string]string{f: filepath.Join(t.TempDir(), "x.json")})); err == nil {
			t.Errorf("-share with -%s accepted", f)
		}
	}
	o := shareOpts("", map[string]string{"key-file": filepath.Join(t.TempDir(), "k.json")})
	o.keepGuests = true
	if _, err := prepareHost(o); err == nil {
		t.Error("-keep-guests accepted in scripted mode")
	}
	if _, err := prepareHost(shareOpts("Game", nil)); err == nil {
		t.Error("uppercase share name accepted")
	}
}

func TestScriptedModeKeepsNoRecord(t *testing.T) {
	useConfigDir(t)
	kf := filepath.Join(t.TempDir(), "k.json")
	hs := start(t, shareOpts("", map[string]string{"key-file": kf, "tcp": "7777"}))
	addGuest(t, hs)
	if _, err := prepareHost(shareOpts("", map[string]string{"key-file": kf})); errorCode(err) != "share-busy" {
		t.Errorf("second scripted start: %v", err)
	}
	hs.Release()
	start(t, shareOpts("", map[string]string{"key-file": kf, "target": "10.0.0.2", "tcp": "7777"})).Release()
	if _, err := os.Stat(filepath.Join(filepath.Dir(kf), "share.json")); !os.IsNotExist(err) {
		t.Error("scripted mode wrote a service record")
	}
}

func TestSharesListIsReadOnly(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	start(t, shareOpts("", nil)).Release()
	start(t, shareOpts("idle", map[string]string{"tcp": "7777", "udp": ""})).Release()
	running := start(t, shareOpts("busy", ports()))
	defer running.Release()
	addGuest(t, running)
	os.MkdirAll(shareDir("fresh"), 0o700) // created, never recorded
	os.WriteFile(filepath.Join(shareDir("fresh"), "friends.json"), []byte("{"), 0o600)

	// A rotation in progress on "idle" must be left exactly as it is.
	staging := stagingPath(filepath.Join(shareDir("idle"), "host-key.json"))
	os.WriteFile(staging, []byte("staged"), 0o600)
	os.WriteFile(filepath.Join(shareDir("idle"), "share.json"), []byte("{"), 0o600)

	var out bytes.Buffer
	if err := runSharesCmd(nil, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"(default)", "busy", "running", "idle", "stopped", "record-invalid", "fresh", "not recorded yet",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("listing missing %q:\n%s", want, text)
		}
	}
	lines := strings.Split(text, "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "busy ") && !strings.HasSuffix(strings.TrimSpace(l), " 1") {
			t.Errorf("busy row should count 1 friend: %q", l)
		}
	}
	// The JSON form lists the same shares, for the companion.
	out.Reset()
	if err := runSharesCmd([]string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var list sharesList
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		t.Fatalf("%v:\n%s", err, out.String())
	}
	if list.Schema != listSchema || len(list.Shares) != 4 {
		t.Fatalf("schema %d, %d shares:\n%s", list.Schema, len(list.Shares), out.String())
	}
	byName := map[string]shareInfo{}
	for _, s := range list.Shares {
		byName[s.Name] = s
	}
	if d := byName[""]; !d.Default || d.Status != "stopped" || d.Record == nil || d.Record.App != appCustom ||
		d.KeyFile != defaultKeyFile() || d.RecordFile != filepath.Join(configDir(), "share.json") {
		t.Errorf("default share: %+v", d)
	}
	if b := byName["busy"]; b.Status != "running" || b.Friends == nil || *b.Friends != 1 || b.Record == nil ||
		b.Record.Target != "127.0.0.1" || len(b.Record.Ports) != 2 || b.Record.Primary == nil || b.Record.Primary.Port != 6969 {
		t.Errorf("busy share: %+v", b)
	}
	if i := byName["idle"]; i.Record != nil || i.RecordError != "record-invalid" || i.Default {
		t.Errorf("idle share: %+v", i)
	}
	if f := byName["fresh"]; f.Record != nil || f.RecordError != "" || f.Status != "stopped" || f.Friends != nil {
		t.Errorf("fresh share: %+v", f)
	}

	// The field names are a published contract (schema 1): pin them.
	var raw struct {
		Schema int              `json:"schema"`
		Shares []map[string]any `json:"shares"`
	}
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, s := range raw.Shares {
		if got := keysOf(s); got != "default,friends,friendsFile,keyFile,name,record,recordError,recordFile,status" {
			t.Errorf("share keys: %s", got)
		}
		if rec, ok := s["record"].(map[string]any); ok {
			if got := keysOf(rec); got != "app,ports,primary,target" {
				t.Errorf("record keys: %s", got)
			}
			for _, p := range rec["ports"].([]any) {
				if got := keysOf(p.(map[string]any)); got != "port,proto" {
					t.Errorf("port keys: %s", got)
				}
			}
		}
	}

	if b, _ := os.ReadFile(staging); string(b) != "staged" {
		t.Error("listing touched a rotation in progress")
	}
	if _, err := os.Stat(shareLockPath("fresh")); !os.IsNotExist(err) {
		t.Error("listing created a lock file")
	}
}

func TestShareRemove(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", ports()))
	id := hs.keys.Node.Public()

	err := removeShare("game", "game", nil, &bytes.Buffer{})
	wantCode(t, err, "share-busy")
	hs.Release()

	if err := removeShare("game", "", strings.NewReader("gmae\n"), &bytes.Buffer{}); err == nil {
		t.Fatal("removed with a wrong confirmation")
	}
	if err := removeShare("nope", "nope", nil, &bytes.Buffer{}); err == nil {
		t.Error("removed a share that doesn't exist")
	}
	var out bytes.Buffer
	if err := removeShare("game", "", strings.NewReader("game\r\n"), &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shareDir("game")); !os.IsNotExist(err) {
		t.Fatal("share folder still there")
	}
	if _, err := os.Stat(shareLockPath("game")); err != nil {
		t.Error("the stable lock file was removed with the share")
	}

	// The same name starts over with a new identity and no guests.
	hs = start(t, shareOpts("game", ports()))
	defer hs.Release()
	if hs.keys.Node.Public() == id || approvedCount(hs.store) != 0 {
		t.Error("recreated share reused the old identity or guests")
	}
}

func TestRecoveryHintNamesTheShare(t *testing.T) {
	useConfigDir(t)
	got := hostCmd(filepath.Join(shareDir("game"), "host-key.json"), "-restore")
	if got != "`potato host -share game -restore`" {
		t.Errorf("hint = %s", got)
	}
	if got := hostCmd(defaultKeyFile(), "-new"); got != "`potato host -new`" {
		t.Errorf("default hint = %s", got)
	}
}

func TestOneLockPerIdentity(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	legacy := start(t, shareOpts("", nil))
	// Scripted mode on the default key is still the default identity.
	_, err := prepareHost(shareOpts("", map[string]string{"friends": filepath.Join(t.TempDir(), "f.json")}))
	wantCode(t, err, "share-busy")
	legacy.Release()

	game := start(t, shareOpts("game", ports()))
	_, err = prepareHost(shareOpts("", map[string]string{"key-file": filepath.Join(shareDir("game"), "host-key.json")}))
	wantCode(t, err, "share-busy")
	game.Release()
}

func TestLockRetriesBriefly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	l, err := tryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(3 * lockRetryWait)
		l.Release() // like `potato shares` probing for a moment
	}()
	l2, err := takeLock(p, "x")
	if err != nil {
		t.Fatalf("a brief holder made the start fail: %v", err)
	}
	l2.Release()
}

func TestLegacyBaselineIsTheDefaultService(t *testing.T) {
	for name, flags := range map[string]map[string]string{
		"explicit defaults": {"tcp": defaultTCP, "udp": defaultUDP, "target": "127.0.0.1"},
		"no flags":          nil,
	} {
		t.Run(name, func(t *testing.T) {
			useConfigDir(t)
			oldDefaultIdentity(t)
			hs := start(t, shareOpts("", nil))
			addGuest(t, hs)
			hs.Release()
			os.Remove(filepath.Join(configDir(), "share.json"))
			start(t, shareOpts("", flags)).Release()
		})
	}
	useConfigDir(t)
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("", nil))
	addGuest(t, hs)
	hs.Release()
	os.Remove(filepath.Join(configDir(), "share.json"))
	_, err := prepareHost(shareOpts("", map[string]string{"target": "127.0.0.2"}))
	wantCode(t, err, "audience-change")
}

func TestOpenShareWithoutRecord(t *testing.T) {
	useConfigDir(t)
	o := shareOpts("pub", ports())
	o.open = true
	start(t, o).Release() // brand new: nobody has the invite yet
	os.Remove(filepath.Join(shareDir("pub"), "share.json"))
	// Without a record, a share says what it shares again.
	o = shareOpts("pub", map[string]string{"target": "10.0.0.5"})
	_, err := prepareHost(o)
	wantCode(t, err, "no-service")
	o = shareOpts("pub", map[string]string{"target": "10.0.0.5", "tcp": "6969", "udp": "25565"})
	o.open = true
	_, err = prepareHost(o)
	wantCode(t, err, "audience-change")
	if !strings.Contains(err.Error(), "anyone with the invite") {
		t.Errorf("error doesn't name the open audience: %v", err)
	}
	o.mode = keysNew // a new invite has no holders yet
	start(t, o).Release()
}

func TestResendReminderSurvivesFailedStart(t *testing.T) {
	useConfigDir(t)
	start(t, shareOpts("game", ports())).Release()
	hs := start(t, shareOpts("game", map[string]string{"udp": ""}))
	hs.Release() // the tunnel never started: no invite shown
	hs = start(t, shareOpts("game", nil))
	if !hs.resend() {
		t.Fatal("the reminder to resend was lost")
	}
	hs.InviteShown()
	hs.Release()
	hs = start(t, shareOpts("game", nil))
	defer hs.Release()
	if hs.resend() {
		t.Error("reminder repeated after the invite was shown")
	}
}

func TestRemoveMissingShareCreatesNothing(t *testing.T) {
	useConfigDir(t)
	if err := removeShare("typo", "typo", nil, &bytes.Buffer{}); err == nil {
		t.Fatal("removed a missing share")
	}
	if _, err := os.Stat(shareLockPath("typo")); !os.IsNotExist(err) {
		t.Error("a lock file was created for a missing share")
	}
}

func TestAudienceWording(t *testing.T) {
	for a, want := range map[audience]string{
		{guests: 1}:             "1 approved friend",
		{guests: 2}:             "2 approved friends",
		{open: true}:            "anyone with the invite (open mode)",
		{guests: 1, open: true}: "1 approved friend and anyone with the invite (open mode)",
	} {
		if got := a.String(); got != want {
			t.Errorf("%+v = %q, want %q", a, got, want)
		}
	}
}

func TestRelativeKeyFileFindsTheSameLock(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	legacy := start(t, shareOpts("", nil))
	defer legacy.Release()
	game := start(t, shareOpts("game", ports()))
	defer game.Release()
	t.Chdir(configDir())
	for _, kf := range []string{"host-key.json", filepath.Join("shares", "game", "host-key.json")} {
		_, err := prepareHost(shareOpts("", map[string]string{"key-file": kf}))
		wantCode(t, err, "share-busy")
	}
}

func TestExplicitDefaultKeyFileIsScripted(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("", nil))
	addGuest(t, hs)
	hs.Release()
	rec := filepath.Join(configDir(), "share.json")
	os.Remove(rec)
	start(t, shareOpts("", map[string]string{"key-file": defaultKeyFile(), "tcp": "7777"})).Release()
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Error("an explicit -key-file wrote the service record")
	}
}

func TestScriptedModeStartsWhenItCantLock(t *testing.T) {
	useConfigDir(t)
	kf := filepath.Join(t.TempDir(), "k.json")
	os.Mkdir(kf+".lock", 0o700) // the lock file can't be created
	hs := start(t, shareOpts("", map[string]string{"key-file": kf, "tcp": "7777"}))
	hs.Release()
	if hs.keys.Node.IsZero() {
		t.Error("no identity")
	}
}

func TestReturningToShownPortsNeedsNoReminder(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", ports()))
	hs.InviteShown()
	hs.Release()
	start(t, shareOpts("game", map[string]string{"tcp": "6969,7000"})).Release() // failed start
	hs = start(t, shareOpts("game", map[string]string{"tcp": "6969"}))
	defer hs.Release()
	if hs.resend() {
		t.Error("reminded to resend an invite friends already hold")
	}
}

func TestRemovePromptDoesntHoldTheLock(t *testing.T) {
	useConfigDir(t)
	start(t, shareOpts("game", ports())).Release()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- removeShare("game", "", pr, io.Discard) }()
	time.Sleep(100 * time.Millisecond) // the prompt is waiting
	if busy, _ := isLocked(shareLockPath("game")); busy {
		t.Error("share reported running while the removal prompt waits")
	}
	pw.Write([]byte("game\n"))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestShareOfRelativeAndCase(t *testing.T) {
	useConfigDir(t)
	dir := filepath.Join(sharesDir(), "fika")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	if got := shareOf("host-key.json"); got != "fika" {
		t.Fatalf("shareOf(relative) = %q, want fika", got)
	}
	if runtime.GOOS == "windows" {
		if got := shareOf(filepath.Join(sharesDir(), "Fika", "Host-Key.json")); got != "fika" {
			t.Fatalf("shareOf(windows mixed case) = %q, want fika", got)
		}
	}
}

func TestCreateOnlyShare(t *testing.T) {
	useConfigDir(t)
	o := shareOpts("movies", map[string]string{"app": "jellyfin"})
	o.createOnly = true
	h := start(t, o)
	addGuest(t, h)
	id := h.keys.Node.Public()
	h.Release()

	// Check the public flag and a second creation with identical settings.
	err := runHost(t.Context(), []string{"-create-only", "-share", "movies", "-app", "jellyfin"}, strings.NewReader(""), io.Discard, io.Discard)
	wantCode(t, err, "share-exists")
	o.createOnly = false
	h = start(t, o)
	defer h.Release()
	if h.keys.Node.Public() != id || approvedCount(h.store) != 1 {
		t.Fatal("creation attempt changed the existing identity or guests")
	}
}
