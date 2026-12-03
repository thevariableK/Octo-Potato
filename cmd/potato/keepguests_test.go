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
	if digest2 == digest || !strings.Contains(err.Error(), "isn't what was confirmed") {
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
	hs := start(t, shareOpts("game", nil))
	addGuest(t, hs)
	hs.Release()
	o := shareOpts("game", map[string]string{"tcp": "6969,8080"})
	_, err := prepareHost(o)
	_, digest := refusal(t, err)

	hs = start(t, shareOpts("game", nil))
	addGuest(t, hs)
	hs.Release()
	_, err = prepareHost(confirmed(o, digest))
	d, _ := refusal(t, err)
	if len(d.Approved) != 2 {
		t.Errorf("details: %+v", d)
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
	hs := start(t, open(nil))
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
	b, _ := os.ReadFile(friends)
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	raw["blocked"] = json.RawMessage("[]")
	b, _ = json.Marshal(raw)
	os.WriteFile(friends, b, 0o600)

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
	start(t, confirmed(o, digest)).Release()
}

// The details are a published contract for the companion: pin the keys.
func TestAudienceDetailsKeys(t *testing.T) {
	d := audienceDetails{Approved: []string{}, Blocked: []string{}}
	var raw map[string]any
	b, _ := json.Marshal(d)
	json.Unmarshal(b, &raw)
	if got := keysOf(raw); got != "approved,blocked,inviteHolders,keyFile,open,recorded,requested,share" {
		t.Errorf("keys: %s", got)
	}
	if raw["recorded"] != nil || raw["approved"] == nil {
		t.Errorf("an unknown baseline must be null and empty lists []: %s", b)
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
		{[]string{"-keep-guests=0123456789abcdef"}, keepFlag{keep: true, digest: "0123456789abcdef"}},
	} {
		if got, err := parse(c.args...); err != nil || got != c.want {
			t.Errorf("%v: %+v, %v", c.args, got, err)
		}
	}
	for _, bad := range []string{"0123", "0123456789ABCDEF", "0123456789abcdeg", "yes"} {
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
	if _, err := prepareHost(o); err == nil {
		t.Error("-keep-guests=<digest> accepted in scripted mode")
	}
}
