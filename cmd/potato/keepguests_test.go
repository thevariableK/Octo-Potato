package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// refusal returns an audience-change refusal's details and digest.
func refusal(t *testing.T, err error) (audienceDetails, string) {
	t.Helper()
	wantCode(t, err, "audience-change")
	var ce *codedError
	errors.As(err, &ce)
	d, ok := ce.Details.(*audienceDetails)
	if !ok {
		t.Fatalf("refusal without details: %v", err)
	}
	digest := d.digest()
	if !strings.Contains(err.Error(), "-keep-guests="+digest) {
		t.Fatalf("refusal doesn't give its digest %s: %v", digest, err)
	}
	return *d, digest
}

func confirmed(o hostOpts, digest string) hostOpts {
	o.keepDigest = digest
	return o
}

func TestKeepGuestsDigestConfirmsExactlyTheRefusal(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", map[string]string{"tcp": "7777", "udp": ""}))
	addGuest(t, hs)
	hs.Release()

	o := shareOpts("game", map[string]string{"target": "192.168.1.20"})
	_, err := prepareHost(o)
	d, digest := refusal(t, err)
	if d.Share != "game" || d.Recorded == nil || d.Recorded.Target != "127.0.0.1" || d.Requested.Target != "192.168.1.20" ||
		len(d.Approved) != 1 || len(d.Blocked) != 0 || d.Open || d.InviteHolders {
		t.Errorf("details: %+v", d)
	}

	// The destination changes between the refusal and the retry: the old
	// confirmation doesn't cover it, and the fresh refusal says so.
	other := shareOpts("game", map[string]string{"target": "192.168.1.30"})
	_, err = prepareHost(confirmed(other, digest))
	_, digest2 := refusal(t, err)
	if digest2 == digest || !strings.Contains(err.Error(), "doesn't match this start") {
		t.Errorf("a confirmation for another destination: %v", err)
	}

	// A digest that was never shown is refused the same way.
	_, err = prepareHost(confirmed(o, "0123456789abcdef"))
	if _, again := refusal(t, err); again != digest {
		t.Errorf("the digest moved without a change: %s, then %s", digest, again)
	}

	// The confirmed change starts and is recorded.
	hs = start(t, confirmed(o, digest))
	hs.Release()
	rec, _ := readRecord(filepath.Join(shareDir("game"), "share.json"))
	if rec.Target.String() != "192.168.1.20" {
		t.Errorf("the confirmed change wasn't recorded: %+v", rec)
	}
	// With nothing left to confirm, a digest is harmless.
	start(t, confirmed(o, digest)).Release()
}

// A new approval between the refusal and the retry changes who the change
// reaches, so the confirmation no longer applies.
func TestKeepGuestsDigestCoversApprovals(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("game", ports()))
	addGuest(t, hs)
	hs.Release()
	o := shareOpts("game", map[string]string{"tcp": "6969,8080"})
	_, err := prepareHost(o)
	_, digest := refusal(t, err)

	hs = start(t, shareOpts("game", nil))
	addGuest(t, hs)
	hs.Release()
	_, err = prepareHost(confirmed(o, digest))
	d, digest2 := refusal(t, err)
	if len(d.Approved) != 2 || !strings.Contains(err.Error(), "doesn't match this start") {
		t.Errorf("details: %+v, err %v", d, err)
	}
	// Two approvals give the same digest on every load: the new one
	// confirms the start.
	start(t, confirmed(o, digest2)).Release()
}

// Another identity behind the same key file is another audience: in open
// mode, holders of a different invite.
func TestKeepGuestsDigestCoversTheIdentity(t *testing.T) {
	useConfigDir(t)
	o := shareOpts("lan", map[string]string{"target": "10.0.0.8"})
	o.open = true
	base := o
	base.set, base.target = map[string]bool{"tcp": true, "udp": true}, "127.0.0.1"
	base.tcp, base.udp = "6969", "25565"
	start(t, base).Release()
	_, err := prepareHost(o)
	_, digest := refusal(t, err)

	b, err := marshalKeys(newHostKeys())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir("lan"), "host-key.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = prepareHost(confirmed(o, digest))
	refusal(t, err)
}

// A digest must not drift between releases or refactors: a host may
// confirm a refusal printed by the potato before an upgrade. The value is
// what potato computed before the details moved into internal/stream.
func TestKeepGuestsDigestIsStable(t *testing.T) {
	d := audienceDetails{
		AudienceChange: stream.AudienceChange{
			Share: "game", KeyFile: "k",
			Requested: shareRecordInfo{App: "fika", Target: "127.0.0.1", Ports: []endpoint{{Proto: "tcp", Port: 6969}}},
			Open:      true, InviteHolders: true, Approved: []string{"aaaa"}, Blocked: []string{"bbbb"},
			// The refusal's own digest is left out.
			Digest: "0000000000000000",
		},
		identity: "nodekey:1", approvedKeys: []string{"nodekey:2"}, blockedKeys: []string{"nodekey:3"},
	}
	if got := d.digest(); got != "d71e5b1b77d4ad77" {
		t.Errorf("digest = %s", got)
	}
}

// Friend IDs abbreviate keys; the digest covers the full keys.
func TestKeepGuestsDigestUsesFullKeys(t *testing.T) {
	a := audienceDetails{AudienceChange: stream.AudienceChange{Approved: []string{"abcde"}, Blocked: []string{}}, approvedKeys: []string{"nodekey:1"}}
	b := a
	b.approvedKeys = []string{"nodekey:2"}
	if a.digest() == b.digest() {
		t.Error("two different friends with one ID give one digest")
	}
}

// The plan's open-share case: no saved approvals, one blocked friend. The
// refusal still applies (anyone with the invite is audience), and removing
// the block between the refusal and the retry needs a fresh one.
func TestKeepGuestsDigestCoversBlocks(t *testing.T) {
	useConfigDir(t)
	open := func(flags map[string]string) hostOpts {
		o := shareOpts("lan", flags)
		o.open = true
		return o
	}
	hs := start(t, open(ports()))
	blocked := key.NewNode().Public()
	hs.store.Allow(blocked)
	if _, err := hs.store.Block(access.ID(blocked)); err != nil {
		t.Fatal(err)
	}
	hs.Release()

	o := open(map[string]string{"target": "10.0.0.8"})
	_, err := prepareHost(o)
	d, digest := refusal(t, err)
	if !d.Open || !d.InviteHolders || len(d.Approved) != 0 || len(d.Blocked) != 1 || d.Blocked[0] != access.ID(blocked) {
		t.Errorf("details: %+v", d)
	}
	if !strings.Contains(err.Error(), "anyone with the invite") {
		t.Errorf("refusal doesn't name invite holders: %v", err)
	}

	// Remove the block by editing the guest list.
	friends := filepath.Join(shareDir("lan"), "friends.json")
	var raw map[string]json.RawMessage
	b, err := os.ReadFile(friends)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	raw["blocked"] = json.RawMessage("[]")
	b, _ = json.Marshal(raw)
	if err := os.WriteFile(friends, b, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = prepareHost(confirmed(o, digest))
	if d, _ := refusal(t, err); len(d.Blocked) != 0 {
		t.Errorf("details after unblocking: %+v", d)
	}
	rec, _ := readRecord(filepath.Join(shareDir("lan"), "share.json"))
	if rec.Target.String() != "127.0.0.1" {
		t.Errorf("a refused start changed the record: %+v", rec)
	}
}

// A share with no recorded baseline shows it as unknown (null).
func TestKeepGuestsDigestWithoutABaseline(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("", map[string]string{"tcp": "7777", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	os.Remove(defaultRecordFile())
	o := shareOpts("", map[string]string{"tcp": "7777", "udp": ""})
	_, err := prepareHost(o)
	d, digest := refusal(t, err)
	if d.Recorded != nil || d.Share != "" || d.KeyFile != defaultKeyFile() {
		t.Errorf("details: %+v", d)
	}
	if !strings.Contains(err.Error(), "-keep-guests to share that with them") {
		t.Errorf("err = %v", err)
	}
	start(t, confirmed(o, digest)).Release()
}

// The details are what the event stream will give the companion: pin the
// keys.
func TestAudienceDetailsKeys(t *testing.T) {
	d := audienceDetails{AudienceChange: stream.AudienceChange{Approved: []string{}, Blocked: []string{}}}
	var raw map[string]any
	b, _ := json.Marshal(d)
	json.Unmarshal(b, &raw)
	if got := keysOf(raw); got != "approved,blocked,inviteHolders,keyFile,open,recorded,requested,share" {
		t.Errorf("keys: %s", got)
	}
	if raw["recorded"] != nil || raw["approved"] == nil {
		t.Errorf("an unknown baseline must be null and empty lists []: %s", b)
	}
	// The refusal adds its digest, which the digest itself leaves out.
	before := d.digest()
	d.Digest = before
	if d.digest() != before {
		t.Error("the digest covers itself")
	}
	b, _ = json.Marshal(d)
	if !strings.Contains(string(b), `"digest":"`+before+`"`) {
		t.Errorf("the refusal's details lack the digest: %s", b)
	}
}

func TestKeepGuestsFlag(t *testing.T) {
	parse := func(args ...string) (keepFlag, error) {
		fs := flag.NewFlagSet("host", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var k keepFlag
		fs.Var(&k, "keep-guests", "")
		return k, fs.Parse(args)
	}
	for _, c := range []struct {
		args []string
		want keepFlag
	}{
		{nil, keepFlag{}},
		{[]string{"-keep-guests"}, keepFlag{keep: true}},
		{[]string{"-keep-guests=true"}, keepFlag{keep: true}},
		{[]string{"-keep-guests=false"}, keepFlag{}},
		{[]string{"-keep-guests=1"}, keepFlag{keep: true}},
		{[]string{"-keep-guests=F"}, keepFlag{}},
		{[]string{"-keep-guests=0123456789abcdef"}, keepFlag{keep: true, digest: "0123456789abcdef"}},
		{[]string{"-keep-guests=0123456789ABCDEF"}, keepFlag{keep: true, digest: "0123456789abcdef"}},
	} {
		if got, err := parse(c.args...); err != nil || got != c.want {
			t.Errorf("%v: %+v, %v", c.args, got, err)
		}
	}
	for _, bad := range []string{"", "0123", "0123456789abcdeg", "yes"} {
		if _, err := parse("-keep-guests=" + bad); err == nil {
			t.Errorf("-keep-guests=%s accepted", bad)
		}
	}
	// A bare flag never swallows the next argument.
	fs := flag.NewFlagSet("host", flag.ContinueOnError)
	var k keepFlag
	fs.Var(&k, "keep-guests", "")
	fs.Parse([]string{"-keep-guests", "extra"})
	if fs.NArg() != 1 || !k.keep || k.digest != "" {
		t.Errorf("bare flag: %+v, args %v", k, fs.Args())
	}
}

func TestKeepGuestsDigestRefusedInScriptedMode(t *testing.T) {
	useConfigDir(t)
	o := shareOpts("", map[string]string{"key-file": filepath.Join(t.TempDir(), "k.json")})
	o.keepDigest = "0123456789abcdef"
	if _, err := prepareHost(o); err == nil || !strings.Contains(err.Error(), "-keep-guests applies to saved shares") {
		t.Errorf("-keep-guests=<digest> in scripted mode: %v", err)
	}
}
