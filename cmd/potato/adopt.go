package main

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// `potato share adopt <name>` moves the default host identity (the one
// plain `potato host` uses) into a saved share, as a custom share: its
// invite, approved and blocked friends, and service record carry over.
// Binding it to an app is a later `potato host -share <name> -app <id>`.
//
// The move survives the process being killed at any point. Its durable
// evidence, written in this order, is:
//
//  1. an intent (adopt-intent.json in the config folder) naming the
//     transaction, the destination and digests of the exact key, guest
//     list and record bytes being moved;
//  2. a staging folder, shares/.adopt-<tx>/, holding copies of those files
//     and a .adopt-tx file naming the transaction (not a valid share name,
//     so nothing lists or starts it);
//  3. the staging folder renamed to shares/<name>/ (publication);
//  4. after the published files are read back and match the digests, the
//     adopted marker (adopted.json in the config folder);
//  5. the default identity's files removed, then the .adopt-tx file, then
//     the intent.
//
// Recovery (resolveAdoption) finishes a move whose marker exists or whose
// published copy carries this transaction and matches the digests. It
// undoes a move whose publication never happened, but only while the
// default identity's key is still byte-for-byte the one recorded in the
// intent. Anything else is reported and both copies are kept.
//
// While an intent exists, the default identity and the destination share
// refuse to start and the destination can't be removed. After the move,
// the default identity refuses to start (it would mint a new invite
// without saying so) until `potato host -new` asks for a fresh one.
//
// Interruption here means the process ending (a crash, a kill, Ctrl+C).
// Durability across power loss depends on the filesystem flushing renames,
// which potato doesn't force and doesn't claim.

const adoptVersion = 1

// adoptStep is called before each durable step of an adoption. Tests make
// it fail or exit to simulate an interruption there.
var adoptStep = func(op string) error { return nil }

const (
	stepAdoptIntent  = "write-intent"
	stepAdoptStage   = "stage"
	stepAdoptPublish = "publish"
	stepAdoptMark    = "mark"
	stepAdoptClean   = "clean-default"
	stepAdoptFinish  = "finish"
)

// adoptSteps lists the steps in order, for tests.
var adoptSteps = []string{stepAdoptIntent, stepAdoptStage, stepAdoptPublish, stepAdoptMark, stepAdoptClean, stepAdoptFinish}

// adoptTxFile names the transaction inside a staged or published share.
const adoptTxFile = ".adopt-tx"

func adoptIntentPath() string          { return filepath.Join(configDir(), "adopt-intent.json") }
func adoptedMarkerPath() string        { return filepath.Join(configDir(), "adopted.json") }
func adoptStagingDir(tx string) string { return filepath.Join(sharesDir(), ".adopt-"+tx) }
func defaultFriendsFile() string       { return access.DefaultPath(defaultKeyFile()) }
func defaultRecordFile() string        { return filepath.Join(configDir(), "share.json") }

// adoptIntent is written before anything is copied.
type adoptIntent struct {
	Version int    `json:"version"`
	Tx      string `json:"tx"`
	Name    string `json:"name"`
	// Public is the identity's public key, for people reading the file.
	Public string `json:"public"`
	// Keys, Guests and Record are SHA-256 digests of the exact bytes moved;
	// Guests is "" when the default identity had no guest list.
	Keys   string `json:"keys"`
	Guests string `json:"guests"`
	Record string `json:"record"`
}

// adoptedMarker says the default identity now lives in a share.
type adoptedMarker struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Public  string `json:"public"`
	Tx      string `json:"tx"`
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fileDigest returns the digest of the file at p, or "" if it doesn't exist.
func fileDigest(p string) (string, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return digest(b), nil
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// readJSONFile decodes path into v. A missing file is os.ErrNotExist.
func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// errIntentDamaged marks an intent file that can't be trusted.
var errIntentDamaged = errors.New("adoption intent damaged")

// validTx is the transaction ID adopt writes: 16 lowercase hex digits. It
// names a folder that rollback deletes, so nothing else is accepted.
func validTx(tx string) bool {
	if len(tx) != 16 {
		return false
	}
	for _, c := range tx {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

func readAdoptIntent() (adoptIntent, error) {
	var it adoptIntent
	b, err := os.ReadFile(adoptIntentPath())
	if errors.Is(err, os.ErrNotExist) {
		return it, err
	}
	if err != nil {
		return it, &codedError{Code: "adopt-conflict", Err: err, Msg: fmt.Sprintf(
			"%s, which records an unfinished `potato share adopt`, can't be read (%v); try again", adoptIntentPath(), err)}
	}
	err = json.Unmarshal(b, &it)
	if err == nil && (!validTx(it.Tx) || checkShareName(it.Name) != nil || it.Keys == "" || it.Record == "") {
		err = errors.New("fields are missing or invalid")
	}
	if err != nil {
		return it, &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"%s, which records an unfinished `potato share adopt`, is damaged (%v), so potato won't guess how far the move got. Run `potato share adopt <name>` to have it checked: if nothing was staged or published, it's cleared", adoptIntentPath(), err),
			Err: errIntentDamaged}
	}
	return it, nil
}

func readAdoptedMarker() (adoptedMarker, error) {
	var m adoptedMarker
	err := readJSONFile(adoptedMarkerPath(), &m)
	if err == nil && (checkShareName(m.Name) != nil || m.Public == "") {
		err = errors.New("fields are missing or invalid")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return m, &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"%s, which says the default identity moved into a share, is damaged (%v). If it did move, start that share with `potato host -share <name>`; if it didn't, delete the file", adoptedMarkerPath(), err)}
	}
	return m, err
}

// adoptEvidence returns a share folder, staged or published, that carries
// an adoption transaction, or "".
func adoptEvidence() (string, error) {
	entries, err := os.ReadDir(sharesDir())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		dir := filepath.Join(sharesDir(), e.Name())
		if strings.HasPrefix(e.Name(), ".adopt-") {
			return dir, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, adoptTxFile)); err == nil {
			return dir, nil
		} else if !errors.Is(err, os.ErrNotExist) && e.IsDir() {
			return "", err
		}
	}
	return "", nil
}

// adoptionInfo is an unfinished adoption, for `potato shares -json`.
type adoptionInfo = lists.Adoption

func pendingAdoption() *adoptionInfo {
	it, err := readAdoptIntent()
	switch {
	case err == nil:
		return &adoptionInfo{Name: it.Name, Error: "adopt-pending"}
	case errors.Is(err, os.ErrNotExist):
		return nil
	}
	return &adoptionInfo{Error: cmp.Or(errorCode(err), "error")}
}

// adoptedTo is where the default identity moved, for `potato shares
// -json`; nil when plain `potato host` isn't refused for it. It only reads.
func adoptedTo() *stream.IdentityAdopted {
	_, err := checkAdoption(true, "", false)
	var ce *codedError
	if errors.As(err, &ce) && ce.Code == "identity-adopted" {
		if d, ok := ce.Details.(stream.IdentityAdopted); ok {
			return &d
		}
	}
	return nil
}

func adoptPending(it adoptIntent) error {
	return &codedError{Code: "adopt-pending", Msg: fmt.Sprintf(
		"moving the default identity into share %q was interrupted. Run `potato share adopt %s` to finish or undo it", it.Name, it.Name)}
}

// checkAdoption refuses to start or remove an identity that an adoption
// is moving, or the default identity once it has moved. It runs under the
// identity's lock. newIdentity is -new on the default identity: it may
// start over, and the caller clears the marker once the new key exists.
func checkAdoption(defaultIdentity bool, share string, newIdentity bool) (clearMarker bool, err error) {
	if configDir() == "" {
		return false, nil
	}
	it, err := readAdoptIntent()
	switch {
	case err == nil:
		if defaultIdentity || it.Name == share {
			return false, adoptPending(it)
		}
	case !errors.Is(err, os.ErrNotExist):
		if defaultIdentity || share != "" {
			return false, err
		}
	}
	if !defaultIdentity {
		return false, nil
	}
	m, err := readAdoptedMarker()
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case newIdentity:
		return true, nil
	}
	// A default key other than the one that moved means -new already made
	// a fresh identity and only failed to remove the marker: clear it now.
	if b, err := os.ReadFile(defaultKeyFile()); err == nil {
		if k, err := decodeKeys(b); err == nil && k.Node.Public().String() != m.Public {
			return true, nil
		}
	}
	if _, err := os.Stat(shareDir(m.Name)); errors.Is(err, os.ErrNotExist) {
		return false, &codedError{Code: "identity-adopted", Details: stream.IdentityAdopted{Share: m.Name, Removed: true}, Msg: fmt.Sprintf(
			"the default host identity moved to share %q (`potato share adopt`), which has since been removed, and its invite with it. Run `potato host -new` with what to share (-app <id>, or -tcp/-udp) for a fresh default identity with a new invite",
			m.Name)}
	}
	return false, &codedError{Code: "identity-adopted", Details: stream.IdentityAdopted{Share: m.Name}, Msg: fmt.Sprintf(
		"the default host identity moved to share %q (`potato share adopt`), with its invite and friends. Start it with `potato host -share %s`, or run `potato host -new` with what to share for a fresh default identity with a new invite",
		m.Name, m.Name)}
}

// clearAdoptedMarker is called once `potato host -new` has made a fresh
// default identity.
func clearAdoptedMarker() {
	m, err := readAdoptedMarker()
	if err != nil {
		return
	}
	if err := removeIfExists(adoptedMarkerPath()); err != nil {
		log.Printf("warning: couldn't remove %s (%v); the next plain start may ask for -new again", adoptedMarkerPath(), err)
		return
	}
	log.Printf("note: this is a new default identity; share %q keeps the one it adopted", m.Name)
}

// runShareAdopt is `potato share adopt <name>`.
func runShareAdopt(name string, out io.Writer) error {
	if err := checkShareName(name); err != nil {
		return err
	}
	if configDir() == "" {
		return errors.New("share adopt: no config folder found")
	}
	// The default identity's lock first, then the share's, as everywhere.
	ll, err := takeLock(legacyLockPath(), "the default host identity")
	if err != nil {
		return err
	}
	defer ll.Release()

	it, err := readAdoptIntent()
	pending := err == nil
	switch {
	case pending && it.Name != name:
		return &codedError{Code: "adopt-pending", Msg: fmt.Sprintf(
			"moving the default identity into share %q is unfinished. Run `potato share adopt %s` first to finish or undo it", it.Name, it.Name)}
	case errors.Is(err, errIntentDamaged):
		// A damaged intent with nothing staged or published means the move
		// never got past writing it: there's nothing to undo.
		found, eerr := adoptEvidence()
		if eerr != nil {
			return fmt.Errorf("checking %s: %w", sharesDir(), eerr)
		}
		_, merr := readAdoptedMarker()
		if found != "" || !errors.Is(merr, os.ErrNotExist) {
			where := found
			if where == "" {
				where = adoptedMarkerPath()
			}
			return &codedError{Code: "adopt-conflict", Err: err, Msg: fmt.Sprintf(
				"%s is damaged, and the move it records got further: %s exists. potato won't guess which copy of the identity to keep. If %s still exists, it's the original: delete %s, %s and any shares/.adopt-* folder, and adopt again. Otherwise the identity is in the share folder with a .adopt-tx file: delete that file, %s and %s, and start it with -share",
				adoptIntentPath(), where, defaultKeyFile(), adoptIntentPath(), adoptedMarkerPath(), adoptIntentPath(), filepath.Join(sharesDir(), ".adopt-*"))}
		}
		if rerr := removeIfExists(adoptIntentPath()); rerr != nil {
			return fmt.Errorf("clearing the damaged %s: %w", adoptIntentPath(), rerr)
		}
		fmt.Fprintf(out, "Cleared a damaged record of an adoption that never copied anything.\n")
	case !pending && !errors.Is(err, os.ErrNotExist):
		return err
	}
	if !pending {
		// Report a taken name before a running one: stopping it won't help.
		// (adopt checks both again under the lock.)
		if _, merr := readAdoptedMarker(); errors.Is(merr, os.ErrNotExist) {
			if _, err := os.Stat(shareDir(name)); err == nil {
				return shareExists(name)
			}
		}
	}
	nl, err := takeLock(shareLockPath(name), fmt.Sprintf("share %q", name))
	if err != nil {
		return err
	}
	defer nl.Release()

	if pending {
		finished, err := resolveAdoption(it)
		if err != nil {
			return err
		}
		if finished {
			fmt.Fprintf(out, "Finished moving the default identity into share %q. Start it with `potato host -share %s`.\n", name, name)
			return nil
		}
		fmt.Fprintf(out, "Undid an unfinished move into share %q (nothing had been published); moving again.\n", name)
	}
	return adopt(name, out)
}

// adopt moves the default identity into share name. Both locks are held.
func adopt(name string, out io.Writer) error {
	if m, err := readAdoptedMarker(); err == nil {
		return &codedError{Code: "identity-adopted", Msg: fmt.Sprintf(
			"the default host identity already moved to share %q; there's nothing left to adopt", m.Name)}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dest := shareDir(name)
	if _, err := os.Stat(dest); err == nil {
		return shareExists(name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Read everything first; nothing is written until it all checks out.
	keys, err := loadOrCreateKeys(defaultKeyFile(), keysExisting)
	if errors.Is(err, errNoIdentity) {
		return &codedError{Code: "nothing-to-adopt", Msg: "there's no default host identity to adopt: plain `potato host` has never run here (or its key files are gone)"}
	}
	if err != nil {
		return err
	}
	keyBytes, err := os.ReadFile(defaultKeyFile())
	if err != nil {
		return fmt.Errorf("reading %s: %w", defaultKeyFile(), err)
	}
	if k, err := decodeKeys(keyBytes); err != nil || !sameIdentity(k, keys) {
		return fmt.Errorf("%s changed while being read; try again", defaultKeyFile())
	}

	friendsBytes, err := os.ReadFile(defaultFriendsFile())
	haveFriends := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading %s: %w. Nothing was moved", defaultFriendsFile(), err)
	}
	guests := 0
	if haveFriends {
		st, err := access.Load(defaultFriendsFile(), false, func(string, []byte) error { return errors.New("read only") })
		if err != nil {
			return fmt.Errorf("%w. Nothing was moved", err)
		}
		guests = approvedCount(st)
	}

	recordBytes, err := os.ReadFile(defaultRecordFile())
	if errors.Is(err, os.ErrNotExist) {
		return &codedError{Code: "record-missing", Msg: "there's no record yet of what the default identity shares. Run `potato host` once, with the ports you use, so potato records it (and asks first if that reaches approved friends with anything new); then adopt"}
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", defaultRecordFile(), err)
	}
	if _, err := readRecord(defaultRecordFile()); err != nil {
		return err
	}

	txb := make([]byte, 8)
	if _, err := rand.Read(txb); err != nil {
		return err
	}
	it := adoptIntent{
		Version: adoptVersion, Tx: hex.EncodeToString(txb), Name: name,
		Public: keys.Node.Public().String(),
		Keys:   digest(keyBytes), Record: digest(recordBytes),
	}
	if haveFriends {
		it.Guests = digest(friendsBytes)
	}

	if err := step2(stepAdoptIntent, func() error { return writeJSONFile(adoptIntentPath(), it) }); err != nil {
		return fmt.Errorf("starting the move: %w. Nothing was moved", err)
	}
	staging := adoptStagingDir(it.Tx)
	err = step2(stepAdoptStage, func() error {
		files := map[string][]byte{
			"host-key.json":             keyBytes,
			backupPath("host-key.json"): keyBytes,
			"share.json":                recordBytes,
			adoptTxFile:                 []byte(it.Tx),
		}
		if haveFriends {
			files["friends.json"] = friendsBytes
		}
		for f, b := range files {
			if err := writeFileAtomic(filepath.Join(staging, f), b); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = step2(stepAdoptPublish, func() error { return os.Rename(staging, dest) })
	}
	if err != nil {
		// Probably not published, but a rename can report failure after it
		// happened: decide from what's on disk, as recovery does.
		finished, rerr := resolveAdoption(it)
		switch {
		case rerr != nil:
			if errorCode(rerr) != "" {
				return &codedError{Code: errorCode(rerr), Err: rerr, Msg: fmt.Sprintf(
					"moving into share %q: %v; sorting it out also failed: %v", name, err, rerr)}
			}
			return &codedError{Code: "adopt-pending", Err: rerr, Msg: fmt.Sprintf(
				"moving into share %q: %v; sorting it out also failed: %v. Run `potato share adopt %s` again", name, err, rerr, name)}
		case !finished:
			return fmt.Errorf("moving into share %q: %w. Nothing was moved", name, err)
		}
	} else if err := finishAdoption(it); err != nil {
		return err
	}
	fmt.Fprintf(out, "Moved the default host identity into share %q: its invite and %s carry over.\n", name, plural(guests, "approved friend"))
	fmt.Fprintf(out, "Start it with `potato host -share %s`. To share an app from the catalog with it, add -app once (for example `potato host -share %s -app fika`).\n", name, name)
	fmt.Fprintf(out, "Plain `potato host` now asks for -new before making a fresh default identity.\n")
	return nil
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// step2 runs f after the adoptStep hook.
func step2(op string, f func() error) error {
	if err := adoptStep(op); err != nil {
		return err
	}
	return f()
}

// verifyPublished checks the published share is exactly what the intent
// describes.
func verifyPublished(it adoptIntent) error {
	dir := shareDir(it.Name)
	tx, err := os.ReadFile(filepath.Join(dir, adoptTxFile))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(tx)) != it.Tx {
		return fmt.Errorf("%s belongs to another move", dir)
	}
	for f, want := range map[string]string{"host-key.json": it.Keys, "friends.json": it.Guests, "share.json": it.Record} {
		got, err := fileDigest(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("%s doesn't match what was moved", filepath.Join(dir, f))
		}
	}
	return nil
}

// finishAdoption verifies the published share, marks the default identity
// adopted and removes its files. Both locks are held.
func finishAdoption(it adoptIntent) error {
	if err := verifyPublished(it); err != nil {
		return &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"checking the moved share %q: %v. The default identity's files are untouched; both copies are kept", it.Name, err)}
	}
	m := adoptedMarker{Version: adoptVersion, Name: it.Name, Public: it.Public, Tx: it.Tx}
	if err := step2(stepAdoptMark, func() error { return writeJSONFile(adoptedMarkerPath(), m) }); err != nil {
		return &codedError{Code: "adopt-pending", Err: err, Msg: fmt.Sprintf(
			"share %q is in place but the move isn't recorded yet (%v); run `potato share adopt %s` again to finish", it.Name, err, it.Name)}
	}
	return completeAdoption(it)
}

// completeAdoption runs once the marker exists: it removes the default
// identity's files, then the transaction file and the intent. Rerunning it
// is harmless.
func completeAdoption(it adoptIntent) error {
	unfinished := func(err error) error {
		return &codedError{Code: "adopt-pending", Err: err, Msg: fmt.Sprintf(
			"share %q is ready, but cleaning up after the move failed (%v); run `potato share adopt %s` again to finish", it.Name, err, it.Name)}
	}
	// The default identity's files go only while the share still holds the
	// identity: never delete the last copy, whatever happened to the share.
	got, err := fileDigest(filepath.Join(shareDir(it.Name), "host-key.json"))
	if err != nil {
		return unfinished(err)
	}
	if got != it.Keys {
		return lostShare(it)
	}
	k := defaultKeyFile()
	err = step2(stepAdoptClean, func() error {
		for _, p := range []string{defaultRecordFile(), defaultFriendsFile(), stagingPath(k), backupPath(k), k} {
			if err := removeIfExists(p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return unfinished(err)
	}
	err = step2(stepAdoptFinish, func() error {
		if err := removeIfExists(filepath.Join(shareDir(it.Name), adoptTxFile)); err != nil {
			return err
		}
		return removeIfExists(adoptIntentPath())
	})
	if err != nil {
		return unfinished(err)
	}
	return nil
}

// lostShare handles a recorded move whose share no longer holds the
// identity (it was removed or changed by hand before cleanup finished).
// If the default identity's key is intact, the move is undone: the marker
// goes, then the intent, and the default identity starts as before (its
// guest list and record may already be gone). If that key is gone too,
// the identity is lost: the move is closed and the marker stays, so plain
// starts say so. Otherwise both are kept for a person to sort out.
func lostShare(it adoptIntent) error {
	have, err := fileDigest(defaultKeyFile())
	if err != nil {
		return err
	}
	if have != it.Keys && have != "" {
		return &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"share %q no longer holds the identity being moved, and %s holds a different one. potato won't guess: delete %s and %s once you've decided which to keep",
			it.Name, defaultKeyFile(), adoptIntentPath(), adoptedMarkerPath())}
	}
	// The share's transaction file goes first, so an interruption from here
	// on comes back to this function (marker) or to a plain rollback.
	tx := filepath.Join(shareDir(it.Name), adoptTxFile)
	if b, err := os.ReadFile(tx); err == nil && strings.TrimSpace(string(b)) == it.Tx {
		if err := removeIfExists(tx); err != nil {
			return err
		}
	}
	if have == it.Keys {
		if err := removeIfExists(adoptedMarkerPath()); err != nil {
			return err
		}
		if err := removeIfExists(adoptIntentPath()); err != nil {
			return err
		}
		return &codedError{Code: "adopt-undone", Msg: fmt.Sprintf(
			"share %q no longer holds the identity being moved, so the move was undone: plain `potato host` uses it again (with %s if it's still there)", it.Name, defaultFriendsFile())}
	}
	if err := removeIfExists(adoptIntentPath()); err != nil {
		return err
	}
	return &codedError{Code: "identity-lost", Msg: fmt.Sprintf(
		"share %q no longer holds the identity being moved, and the default copy was already removed: that identity and its invite are gone. Run `potato host -new` with what to share (-app <id>, or -tcp/-udp) for a fresh one", it.Name)}
}

// rollbackAdoption undoes a move that was never published: it removes the
// staging folder and the intent. It refuses unless the default identity's
// key is still exactly the one being moved, so the staging copy is never
// the only one.
func rollbackAdoption(it adoptIntent) error {
	got, err := fileDigest(defaultKeyFile())
	if err != nil {
		return err
	}
	if got != it.Keys {
		return &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"moving the default identity into share %q stopped before the share was published, and %s no longer holds the identity being moved. Nothing was deleted: the copy is in %s. Recover the key from there, or remove that folder and %s to give up the move",
			it.Name, defaultKeyFile(), adoptStagingDir(it.Tx), adoptIntentPath())}
	}
	if err := os.RemoveAll(adoptStagingDir(it.Tx)); err != nil {
		return err
	}
	return removeIfExists(adoptIntentPath())
}

// resolveAdoption deals with an unfinished move found on disk: it finishes
// one that got published, and undoes one that didn't. Both locks are held.
func resolveAdoption(it adoptIntent) (finished bool, err error) {
	m, err := readAdoptedMarker()
	switch {
	case err == nil && m.Tx != it.Tx:
		return false, &codedError{Code: "adopt-conflict", Msg: fmt.Sprintf(
			"%s and %s describe different moves; potato won't guess. Both copies are kept", adoptIntentPath(), adoptedMarkerPath())}
	case err == nil:
		return true, completeAdoption(it)
	case !errors.Is(err, os.ErrNotExist):
		return false, err
	}
	tx, err := os.ReadFile(filepath.Join(shareDir(it.Name), adoptTxFile))
	switch {
	case err == nil && strings.TrimSpace(string(tx)) == it.Tx:
		return true, finishAdoption(it)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return false, fmt.Errorf("checking share %q: %w", it.Name, err)
	}
	// Never published (or the name now holds something else): undo.
	return false, rollbackAdoption(it)
}

// adoptionNote describes an unfinished move for `potato shares`, or "".
func adoptionNote() string {
	it, err := readAdoptIntent()
	switch {
	case err == nil:
		return fmt.Sprintf("Moving the default identity into share %q was interrupted; `potato share adopt %s` finishes or undoes it.", it.Name, it.Name)
	case errors.Is(err, os.ErrNotExist):
		return ""
	}
	return "An unfinished `potato share adopt` can't be read: " + err.Error()
}

func shareExists(name string) error {
	return &codedError{Code: "share-exists", Msg: fmt.Sprintf("share %q already exists; pick another name for the default identity", name)}
}
