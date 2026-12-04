package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// legacySnapshot is the default identity's files before a move.
type legacySnapshot struct {
	keys            hostKeys
	keyBytes        []byte
	friends, record []byte
}

// legacyHost runs plain `potato host` once with one approved and one
// blocked friend, and returns its files.
func legacyHost(t *testing.T) legacySnapshot {
	t.Helper()
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("", nil))
	addGuest(t, hs)
	k := key.NewNode().Public()
	hs.store.Allow(k)
	if _, err := hs.store.Block(access.ID(k)); err != nil {
		t.Fatal(err)
	}
	s := legacySnapshot{keys: hs.keys}
	hs.Release()
	var err error
	if s.keyBytes, err = os.ReadFile(defaultKeyFile()); err != nil {
		t.Fatal(err)
	}
	if s.friends, err = os.ReadFile(defaultFriendsFile()); err != nil {
		t.Fatal(err)
	}
	if s.record, err = os.ReadFile(defaultRecordFile()); err != nil {
		t.Fatal(err)
	}
	return s
}

func adoptInto(t *testing.T, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runShareAdopt(name, &out); err != nil {
		t.Fatalf("adopt %s: %v\n%s", name, err, out.String())
	}
	return out.String()
}

// checkAdopted verifies a finished move of s into share name.
func checkAdopted(t *testing.T, s legacySnapshot, name string) {
	t.Helper()
	dir := shareDir(name)
	for f, want := range map[string][]byte{"host-key.json": s.keyBytes, "friends.json": s.friends, "share.json": s.record} {
		if got, err := os.ReadFile(filepath.Join(dir, f)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v, content matches %v", f, err, bytes.Equal(got, want))
		}
	}
	for _, p := range []string{defaultKeyFile(), backupPath(defaultKeyFile()), defaultFriendsFile(), defaultRecordFile(),
		adoptIntentPath(), filepath.Join(dir, adoptTxFile)} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after the move (%v)", p, err)
		}
	}
	if ents, _ := filepath.Glob(filepath.Join(sharesDir(), ".adopt-*")); len(ents) != 0 {
		t.Errorf("staging left behind: %v", ents)
	}
	if m, err := readAdoptedMarker(); err != nil || m.Name != name {
		t.Errorf("marker: %+v, %v", m, err)
	}
	// The share starts with the same identity, friends and service.
	hs := start(t, shareOpts(name, nil))
	defer hs.Release()
	if !sameIdentity(hs.keys, s.keys) {
		t.Error("the share has a different identity")
	}
	if n := approvedCount(hs.store); n != 1 {
		t.Errorf("%d approved friends, want 1", n)
	}
	blocked := 0
	for _, e := range hs.store.List() {
		if e.Status == access.Blocked {
			blocked++
		}
	}
	if blocked != 1 {
		t.Errorf("%d blocked friends, want 1", blocked)
	}
	if hs.rec.App != appCustom || hs.rec.portList() != "tcp 6969, udp 25565" || hs.tag != appCustom {
		t.Errorf("share record %+v, tag %q", hs.rec, hs.tag)
	}
}

func TestAdoptMovesTheDefaultIdentity(t *testing.T) {
	useConfigDir(t)
	s := legacyHost(t)
	out := adoptInto(t, "game")
	if !strings.Contains(out, "1 approved friend") {
		t.Errorf("output: %s", out)
	}
	checkAdopted(t, s, "game")
	if note := adoptionNote(); note != "" {
		t.Errorf("finished move still noted: %q", note)
	}

	// Plain host now refuses, even with the key file spelled out, rather
	// than minting a new invite without saying so.
	_, err := prepareHost(shareOpts("", nil))
	wantCode(t, err, "identity-adopted")
	// So does the share list, for programs.
	var listed bytes.Buffer
	var l sharesList
	if err := runSharesCmd([]string{"-json"}, &listed); err != nil || json.Unmarshal(listed.Bytes(), &l) != nil ||
		l.Adopted == nil || *l.Adopted != (stream.IdentityAdopted{Share: "game"}) {
		t.Errorf("shares -json: %v\n%s", err, listed.String())
	}
	// The refusal names the share for programs, which can offer to start it.
	if ce := (*codedError)(nil); !errors.As(err, &ce) || ce.Details != (stream.IdentityAdopted{Share: "game"}) {
		t.Errorf("identity-adopted details: %+v", ce)
	}
	_, err = prepareHost(shareOpts("", map[string]string{"key-file": defaultKeyFile()}))
	wantCode(t, err, "identity-adopted")
	if _, err := os.Stat(defaultKeyFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused start created a key")
	}
	// A second adopt has nothing to move.
	wantCode(t, runShareAdopt("other", &bytes.Buffer{}), "identity-adopted")

	// -new makes a fresh default identity and clears the marker.
	o := shareOpts("", map[string]string{"tcp": "7777"}) // a new identity says what it shares
	o.mode = keysNew
	hs := start(t, o)
	if sameIdentity(hs.keys, s.keys) || approvedCount(hs.store) != 0 {
		t.Error("-new reused the adopted identity or its friends")
	}
	hs.Release()
	if _, err := os.Stat(adoptedMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Error("-new left the marker")
	}
	start(t, shareOpts("", nil)).Release()
}

func TestAdoptThenBindToApp(t *testing.T) {
	useConfigDir(t)
	s := legacyHost(t)
	adoptInto(t, "fika")
	// `potato host -app fika` uses the share named fika and binds it.
	hs := start(t, shareOpts("", map[string]string{"app": "fika"}))
	defer hs.Release()
	if hs.share != "fika" || hs.rec.App != "fika" || hs.tag != "fika" || !sameIdentity(hs.keys, s.keys) || approvedCount(hs.store) != 1 {
		t.Fatalf("bound share: %q app %q tag %q same key %v friends %d", hs.share, hs.rec.App, hs.tag, sameIdentity(hs.keys, s.keys), approvedCount(hs.store))
	}
}

// A Fika host on other ports: plain -tcp/-udp invites are now tagged
// custom, so they adopt and bind once, keeping their ports, invite and
// friends.
func TestAdoptKeepsCustomPortsWhenBinding(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("", map[string]string{"tcp": "7000", "udp": "7001"}))
	if hs.tag != appCustom {
		t.Fatalf("manual-port invite tag %q", hs.tag)
	}
	addGuest(t, hs)
	keys := hs.keys
	hs.Release()
	adoptInto(t, "fika")
	hs = start(t, shareOpts("", map[string]string{"app": "fika"}))
	defer hs.Release()
	if hs.rec.portList() != "tcp 7000, udp 7001" || hs.tag != "fika" || !sameIdentity(hs.keys, keys) || approvedCount(hs.store) != 1 {
		t.Fatalf("bound: ports %q tag %q same key %v friends %d", hs.rec.portList(), hs.tag, sameIdentity(hs.keys, keys), approvedCount(hs.store))
	}
	if p, ok := hs.profile, hs.profile != nil; !ok || p.ID != "fika" {
		t.Fatalf("profile %v", hs.profile)
	}
}

func TestAdoptRefusals(t *testing.T) {
	t.Run("empty installation", func(t *testing.T) {
		useConfigDir(t)
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "nothing-to-adopt")
		if _, err := os.Stat(defaultKeyFile()); !errors.Is(err, os.ErrNotExist) {
			t.Error("adopt minted a key")
		}
	})
	t.Run("no record yet", func(t *testing.T) {
		useConfigDir(t)
		if _, err := loadOrCreateKeys(defaultKeyFile(), keysLoad); err != nil {
			t.Fatal(err)
		}
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "record-missing")
	})
	t.Run("name taken", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		start(t, shareOpts("game", ports())).Release()
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "share-exists")
	})
	t.Run("bad name", func(t *testing.T) {
		useConfigDir(t)
		if err := runShareAdopt("Game", &bytes.Buffer{}); err == nil {
			t.Error("uppercase name accepted")
		}
	})
	t.Run("default host running", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		hs := start(t, shareOpts("", nil))
		defer hs.Release()
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "share-busy")
	})
	t.Run("name taken by a running share", func(t *testing.T) {
		// Stopping it wouldn't help, so the name is what's reported.
		useConfigDir(t)
		legacyHost(t)
		hs := start(t, shareOpts("game", ports()))
		defer hs.Release()
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "share-exists")
	})
	t.Run("missing primary with a backup", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		os.Remove(defaultKeyFile())
		err := runShareAdopt("game", &bytes.Buffer{})
		if !errors.Is(err, errNeedChoice) || !strings.Contains(err.Error(), "-restore") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(shareDir("game")); !errors.Is(err, os.ErrNotExist) {
			t.Error("share created anyway")
		}
	})
	t.Run("damaged guest list", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		os.WriteFile(defaultFriendsFile(), []byte("{"), 0o600)
		if err := runShareAdopt("game", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "Nothing was moved") {
			t.Fatalf("err = %v", err)
		}
		assertNothingMoved(t, "game")
	})
	t.Run("unreadable guest list", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		os.Remove(defaultFriendsFile())
		os.Mkdir(defaultFriendsFile(), 0o700) // reading a folder fails
		if err := runShareAdopt("game", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "Nothing was moved") {
			t.Fatalf("err = %v", err)
		}
		assertNothingMoved(t, "game")
	})
}

func assertNothingMoved(t *testing.T, name string) {
	t.Helper()
	for _, p := range []string{shareDir(name), adoptIntentPath(), adoptedMarkerPath()} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists (%v)", p, err)
		}
	}
	if _, err := os.Stat(defaultKeyFile()); err != nil {
		t.Errorf("default key gone: %v", err)
	}
}

// An interrupted rotation (new key staged, old backup retired, primary
// lost) is finished, and the new identity is what moves.
func TestAdoptFinishesAnInterruptedRotation(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	k := newHostKeys()
	b, _ := marshalKeys(k)
	os.WriteFile(stagingPath(defaultKeyFile()), b, 0o600)
	os.Remove(backupPath(defaultKeyFile()))
	os.Remove(defaultKeyFile())
	adoptInto(t, "game")
	got, err := readKeys(filepath.Join(shareDir("game"), "host-key.json"))
	if err != nil || !sameIdentity(got, k) {
		t.Fatalf("moved identity: %v, staged one %v", err, sameIdentity(got, k))
	}
}

// errAdoptCrash stops an adoption at a step as if the process died there: it
// panics past the code that would otherwise clean up.
var errAdoptCrash = errors.New("simulated crash")

func crashAdoptAt(t *testing.T, at string) {
	t.Helper()
	old := adoptStep
	adoptStep = func(op string) error {
		if op == at {
			panic(errAdoptCrash)
		}
		return nil
	}
	defer func() {
		adoptStep = old
		if r := recover(); r != nil && r != errAdoptCrash {
			panic(r)
		}
	}()
	runShareAdopt("game", &bytes.Buffer{})
	t.Fatalf("adopt ran past step %s", at)
}

func TestAdoptInterruptedAtEveryStep(t *testing.T) {
	for _, at := range adoptSteps {
		t.Run(at, func(t *testing.T) {
			useConfigDir(t)
			s := legacyHost(t)
			crashAdoptAt(t, at)

			_, err := os.Stat(adoptIntentPath())
			if pending := err == nil; pending != (at != stepAdoptIntent) {
				t.Fatalf("intent exists: %v after stopping at %s", pending, at)
			}
			if err == nil {
				// While the move is unfinished, neither identity starts
				// and the destination can't be removed.
				_, err := prepareHost(shareOpts("", nil))
				wantCode(t, err, "adopt-pending")
				_, err = prepareHost(shareOpts("game", nil))
				wantCode(t, err, "adopt-pending")
				if _, err := os.Stat(shareDir("game")); err == nil {
					wantCode(t, removeShare("game", "game", nil, &bytes.Buffer{}), "adopt-pending")
				}
				wantCode(t, runShareAdopt("other", &bytes.Buffer{}), "adopt-pending")
				if !strings.Contains(adoptionNote(), `"game"`) {
					t.Errorf("no note about the unfinished move: %q", adoptionNote())
				}
				// Other shares are unaffected.
				start(t, shareOpts("elsewhere", ports())).Release()
			}

			// Running adopt again finishes or redoes it; a third run has
			// nothing left to do.
			adoptInto(t, "game")
			checkAdopted(t, s, "game")
			wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "identity-adopted")
		})
	}
}

// A move that stopped before publication is only undone while the default
// key is still the one being moved: otherwise the staged copy may be the
// only one, and both are kept.
func TestAdoptRecoveryKeepsBothWhenTheSourceChanged(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	crashAdoptAt(t, stepAdoptPublish)
	it, err := readAdoptIntent()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := marshalKeys(newHostKeys())
	os.WriteFile(defaultKeyFile(), b, 0o600)

	wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "adopt-conflict")
	if _, err := os.Stat(adoptStagingDir(it.Tx)); err != nil {
		t.Errorf("staging removed: %v", err)
	}
	if _, err := os.Stat(adoptIntentPath()); err != nil {
		t.Errorf("intent removed: %v", err)
	}
}

// If something else took the name before recovery, the unpublished move
// is undone (the default identity is intact) and the name is refused.
func TestAdoptRecoveryWithTheNameTaken(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	crashAdoptAt(t, stepAdoptPublish)
	os.MkdirAll(shareDir("game"), 0o700)
	wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "share-exists")
	if _, err := os.Stat(adoptIntentPath()); !errors.Is(err, os.ErrNotExist) {
		t.Error("intent kept after undoing")
	}
	if ents, _ := filepath.Glob(filepath.Join(sharesDir(), ".adopt-*")); len(ents) != 0 {
		t.Errorf("staging kept after undoing: %v", ents)
	}
	if _, err := os.Stat(defaultKeyFile()); err != nil {
		t.Errorf("default key: %v", err)
	}
}

// A published copy that doesn't match the intent is never cleaned up
// after: the default identity's files stay.
func TestAdoptRecoveryRefusesAMismatchedPublication(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	crashAdoptAt(t, stepAdoptMark)
	os.WriteFile(filepath.Join(shareDir("game"), "friends.json"), []byte(`{"allowed":[],"blocked":[]}`), 0o600)
	wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "adopt-conflict")
	if _, err := os.Stat(defaultKeyFile()); err != nil {
		t.Errorf("default key removed: %v", err)
	}
	if _, err := os.Stat(adoptedMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Error("marker written for a mismatched copy")
	}
}

// TestAdoptKilledAtEveryStep ends a real process at each step (the OS
// drops its locks, nothing deferred runs) and recovers in this one.
func TestAdoptKilledAtEveryStep(t *testing.T) {
	if os.Getenv("POTATO_ADOPT_KILL_AT") != "" {
		t.Skip("helper process")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	for _, at := range adoptSteps {
		t.Run(at, func(t *testing.T) {
			useConfigDir(t)
			s := legacyHost(t)
			cmd := exec.Command(exe, "-test.run=^TestAdoptKillHelper$", "-test.count=1")
			cmd.Env = append(os.Environ(), "POTATO_ADOPT_KILL_AT="+at)
			out, err := cmd.CombinedOutput()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 3 {
				t.Fatalf("helper didn't stop at %s: %v\n%s", at, err, out)
			}
			adoptInto(t, "game")
			checkAdopted(t, s, "game")
		})
	}
}

func TestAdoptKillHelper(t *testing.T) {
	at := os.Getenv("POTATO_ADOPT_KILL_AT")
	if at == "" {
		t.Skip("run by TestAdoptKilledAtEveryStep")
	}
	adoptStep = func(op string) error {
		if op == at {
			os.Exit(3)
		}
		return nil
	}
	err := runShareAdopt("game", &bytes.Buffer{})
	fmt.Fprintf(os.Stderr, "adopt finished without stopping at %s: %v\n", at, err)
	os.Exit(1)
}

// A start through -key-file into the destination's folder is that share:
// it waits for the move like -share does.
func TestAdoptPendingCoversKeyFileStarts(t *testing.T) {
	for _, at := range []string{stepAdoptPublish, stepAdoptMark} {
		t.Run(at, func(t *testing.T) {
			useConfigDir(t)
			s := legacyHost(t)
			crashAdoptAt(t, at)
			_, err := prepareHost(shareOpts("", map[string]string{"key-file": filepath.Join(shareDir("game"), "host-key.json")}))
			wantCode(t, err, "adopt-pending")
			adoptInto(t, "game")
			checkAdopted(t, s, "game")
		})
	}
}

// A rename that reports failure after it happened is finished, not undone
// into two live copies of the identity.
func TestAdoptPublishThatFailedLate(t *testing.T) {
	useConfigDir(t)
	s := legacyHost(t)
	old := adoptStep
	t.Cleanup(func() { adoptStep = old })
	adoptStep = func(op string) error {
		if op != stepAdoptPublish {
			return nil
		}
		staged, _ := filepath.Glob(filepath.Join(sharesDir(), ".adopt-*"))
		if len(staged) != 1 {
			t.Fatalf("staged: %v", staged)
		}
		if err := os.Rename(staged[0], shareDir("game")); err != nil {
			t.Fatal(err)
		}
		return errors.New("the rename reported a failure")
	}
	adoptInto(t, "game")
	adoptStep = old
	checkAdopted(t, s, "game")
}

// The intent names a folder that recovery deletes: one that names anything
// else is damaged, and with a move staged nothing is touched.
func TestAdoptRefusesAnIntentWithABadTransaction(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	crashAdoptAt(t, stepAdoptPublish)
	var it adoptIntent
	if err := readJSONFile(adoptIntentPath(), &it); err != nil {
		t.Fatal(err)
	}
	staging := adoptStagingDir(it.Tx)
	it.Tx = "../.."
	if err := writeJSONFile(adoptIntentPath(), it); err != nil {
		t.Fatal(err)
	}
	err := runShareAdopt("game", &bytes.Buffer{})
	wantCode(t, err, "adopt-conflict")
	if !strings.Contains(err.Error(), staging+" exists") {
		t.Errorf("the refusal doesn't name the staged copy: %v", err)
	}
	_, err = prepareHost(shareOpts("", nil))
	wantCode(t, err, "adopt-conflict")
	for _, p := range []string{staging, defaultKeyFile(), adoptIntentPath(), sharesDir()} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if !strings.Contains(adoptionNote(), "can't be read") {
		t.Errorf("note: %q", adoptionNote())
	}
}

// A damaged intent with nothing staged or published never moved anything:
// adopt clears it and goes ahead.
func TestAdoptClearsADamagedIntentThatMovedNothing(t *testing.T) {
	useConfigDir(t)
	s := legacyHost(t)
	os.WriteFile(adoptIntentPath(), []byte(`{"version":1,"tx":`), 0o600)
	_, err := prepareHost(shareOpts("", nil))
	wantCode(t, err, "adopt-conflict")
	out := adoptInto(t, "game")
	if !strings.Contains(out, "Cleared a damaged record") {
		t.Errorf("output: %s", out)
	}
	checkAdopted(t, s, "game")
}

// If -new made a fresh identity but couldn't remove the marker, the next
// plain start clears it instead of asking for -new (and a new invite) again.
func TestAdoptStaleMarkerIsCleared(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	adoptInto(t, "game")
	marker, err := os.ReadFile(adoptedMarkerPath())
	if err != nil {
		t.Fatal(err)
	}
	o := shareOpts("", map[string]string{"tcp": "7777"}) // a new identity says what it shares
	o.mode = keysNew
	hs := start(t, o)
	fresh := hs.keys
	hs.Release()
	os.WriteFile(adoptedMarkerPath(), marker, 0o600)

	hs = start(t, shareOpts("", nil))
	if !sameIdentity(hs.keys, fresh) {
		t.Error("the default identity changed")
	}
	hs.Release()
	if _, err := os.Stat(adoptedMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Error("stale marker kept")
	}
}

// The adopted key copied back to the default path is still refused: the
// marker isn't stale, and the identity would run from two places.
func TestAdoptMarkerRefusesTheAdoptedKeyCopiedBack(t *testing.T) {
	useConfigDir(t)
	s := legacyHost(t)
	adoptInto(t, "game")
	os.WriteFile(defaultKeyFile(), s.keyBytes, 0o600)
	_, err := prepareHost(shareOpts("", nil))
	wantCode(t, err, "identity-adopted")
}

func TestAdoptDamagedMarker(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	adoptInto(t, "game")
	for _, b := range []string{"{", `{"version":1,"name":"game","tx":"0123456789abcdef"}`} {
		os.WriteFile(adoptedMarkerPath(), []byte(b), 0o600)
		_, err := prepareHost(shareOpts("", nil))
		wantCode(t, err, "adopt-conflict")
		if err == nil || !strings.Contains(err.Error(), "delete the file") {
			t.Errorf("%s: err = %v", b, err)
		}
	}
}

// A recorded move whose share was deleted by hand before cleanup finished
// is undone while the default identity is intact, and closed if it isn't.
func TestAdoptShareDeletedBeforeCleanup(t *testing.T) {
	t.Run("default intact", func(t *testing.T) {
		useConfigDir(t)
		s := legacyHost(t)
		crashAdoptAt(t, stepAdoptClean)
		os.RemoveAll(shareDir("game"))
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "adopt-undone")
		for _, p := range []string{adoptIntentPath(), adoptedMarkerPath()} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s kept (%v)", p, err)
			}
		}
		hs := start(t, shareOpts("", nil))
		if !sameIdentity(hs.keys, s.keys) || approvedCount(hs.store) != 1 {
			t.Error("the default identity or its friends changed")
		}
		hs.Release()
		// And it can be adopted again.
		adoptInto(t, "game")
		checkAdopted(t, s, "game")
	})
	t.Run("default gone", func(t *testing.T) {
		useConfigDir(t)
		s := legacyHost(t)
		crashAdoptAt(t, stepAdoptFinish)
		os.RemoveAll(shareDir("game"))
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "identity-lost")
		if _, err := os.Stat(adoptIntentPath()); !errors.Is(err, os.ErrNotExist) {
			t.Error("intent kept")
		}
		_, err := prepareHost(shareOpts("", nil))
		wantCode(t, err, "identity-adopted")
		if err == nil || !strings.Contains(err.Error(), "since been removed") {
			t.Errorf("err = %v", err)
		}
		o := shareOpts("", map[string]string{"tcp": "7777"})
		o.mode = keysNew
		hs := start(t, o)
		if sameIdentity(hs.keys, s.keys) {
			t.Error("-new brought back the lost identity")
		}
		hs.Release()
	})
	t.Run("default replaced", func(t *testing.T) {
		useConfigDir(t)
		legacyHost(t)
		crashAdoptAt(t, stepAdoptFinish)
		os.RemoveAll(shareDir("game"))
		b, _ := marshalKeys(newHostKeys())
		os.WriteFile(defaultKeyFile(), b, 0o600)
		wantCode(t, runShareAdopt("game", &bytes.Buffer{}), "adopt-conflict")
		for _, p := range []string{adoptIntentPath(), adoptedMarkerPath(), defaultKeyFile()} {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
	})
}

// After the adopted share is removed, the refusal doesn't send the host to
// a -share start that would mint a new identity under that name.
func TestAdoptedShareRemoved(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	adoptInto(t, "game")
	if err := removeShare("game", "game", nil, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	_, err := prepareHost(shareOpts("", nil))
	wantCode(t, err, "identity-adopted")
	if !strings.Contains(err.Error(), "since been removed") || strings.Contains(err.Error(), "-share game") {
		t.Errorf("err = %v", err)
	}
}

// `potato shares -json` reports an unfinished move, and null otherwise.
func TestAdoptPendingInSharesJSON(t *testing.T) {
	useConfigDir(t)
	legacyHost(t)
	list := func() map[string]any {
		t.Helper()
		var out bytes.Buffer
		if err := runSharesCmd([]string{"-json"}, &out); err != nil {
			t.Fatal(err)
		}
		var raw map[string]any
		if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if got := keysOf(raw); got != "adoption,schema,shares" {
			t.Errorf("keys: %s", got)
		}
		return raw
	}
	if a := list()["adoption"]; a != nil {
		t.Errorf("adoption = %v with nothing pending", a)
	}
	crashAdoptAt(t, stepAdoptStage)
	a, _ := list()["adoption"].(map[string]any)
	if a == nil || a["name"] != "game" || a["error"] != "adopt-pending" || keysOf(a) != "error,name" {
		t.Errorf("adoption = %v", a)
	}
	os.WriteFile(adoptIntentPath(), []byte("{"), 0o600)
	a, _ = list()["adoption"].(map[string]any)
	if a == nil || a["name"] != "" || a["error"] != "adopt-conflict" {
		t.Errorf("damaged: adoption = %v", a)
	}
}
