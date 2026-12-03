package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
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
	if !strings.Contains(out, "1 approved friend carry") && !strings.Contains(out, "1 approved friend") {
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
	_, err = prepareHost(shareOpts("", map[string]string{"key-file": defaultKeyFile()}))
	wantCode(t, err, "identity-adopted")
	if _, err := os.Stat(defaultKeyFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused start created a key")
	}
	// A second adopt has nothing to move.
	wantCode(t, runShareAdopt("other", &bytes.Buffer{}), "identity-adopted")

	// -new makes a fresh default identity and clears the marker.
	o := shareOpts("", nil)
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
		start(t, shareOpts("game", nil)).Release()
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
				start(t, shareOpts("elsewhere", nil)).Release()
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
