package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
)

func TestHostApp(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("", map[string]string{"app": "jellyfin"}))
	if hs.share != "jellyfin" || hs.tag != "jellyfin" || hs.profile == nil || hs.rec.portList() != "tcp 8096" || hs.fikaDefaults {
		t.Fatalf("share %q tag %q ports %q fikaDefaults %v", hs.share, hs.tag, hs.rec.portList(), hs.fikaDefaults)
	}
	if hs.rec.backend() != 8096 {
		t.Errorf("backend = %d, want the profile's primary 8096", hs.rec.backend())
	}
	addGuest(t, hs)
	hs.Release()

	// A restart repeats the app without naming it again.
	hs = start(t, shareOpts("jellyfin", nil))
	if hs.tag != "jellyfin" || hs.rec.portList() != "tcp 8096" {
		t.Fatalf("restart: tag %q ports %q", hs.tag, hs.rec.portList())
	}
	hs.Release()

	// New ports for the same app keep its friends; a new target doesn't.
	hs = start(t, shareOpts("", map[string]string{"app": "jellyfin", "tcp": "8097"}))
	if hs.rec.portList() != "tcp 8097" || !hs.resend() {
		t.Errorf("ports %q resend %v", hs.rec.portList(), hs.resend())
	}
	hs.Release()
	_, err := prepareHost(shareOpts("jellyfin", map[string]string{"target": "192.168.1.5"}))
	wantCode(t, err, "audience-change")

	// -backend is refused on a saved app share too, not silently dropped.
	_, err = prepareHost(shareOpts("jellyfin", map[string]string{"backend": "8097"}))
	if err == nil || !strings.Contains(err.Error(), "-backend") {
		t.Errorf("-backend on a jellyfin share: %v", err)
	}

	// Another app on the same share is refused.
	_, err = prepareHost(shareOpts("jellyfin", map[string]string{"app": "factorio"}))
	wantCode(t, err, "app-change")
	_, err = prepareHost(shareOpts("jellyfin", map[string]string{"app": "custom"}))
	wantCode(t, err, "app-change")
}

func TestHostAppOverrides(t *testing.T) {
	useConfigDir(t)
	for name, flags := range map[string]map[string]string{
		"unknown app":     {"app": "nosuch"},
		"too many ports":  {"app": "jellyfin", "tcp": "8096,8097"},
		"wrong protocol":  {"app": "factorio", "tcp": "80"},
		"backend":         {"app": "fika", "backend": "6969"},
		"custom no flags": {"app": "custom"},
		"key file":        {"app": "fika", "key-file": filepath.Join(t.TempDir(), "k.json")},
		"custom no ports": {"app": "custom", "tcp": "", "udp": ""},
	} {
		if hs, err := prepareHost(shareOpts("", flags)); err == nil {
			hs.Release()
			t.Errorf("%s: accepted", name)
		}
	}

	// Removing a protocol is allowed; the main endpoint goes with it.
	hs := start(t, shareOpts("", map[string]string{"app": "fika", "udp": ""}))
	if hs.rec.portList() != "tcp 6969" || hs.rec.backend() != 6969 {
		t.Errorf("fika without raid: %q backend %d", hs.rec.portList(), hs.rec.backend())
	}
	hs.Release()
	hs = start(t, shareOpts("", map[string]string{"app": "factorio"}))
	if hs.rec.portList() != "udp 34197" || hs.rec.Primary != nil {
		t.Errorf("factorio: %q primary %v", hs.rec.portList(), hs.rec.Primary)
	}
	hs.Release()
}

func TestBindingCustomShareToApp(t *testing.T) {
	useConfigDir(t)
	// A custom share on Jellyfin's port, with a friend, can take the app:
	// nothing new becomes reachable.
	hs := start(t, shareOpts("media", map[string]string{"tcp": "8096", "udp": ""}))
	if hs.tag != "custom" {
		t.Fatalf("named share without -app: tag %q, want custom", hs.tag)
	}
	addGuest(t, hs)
	hs.Release()
	hs = start(t, shareOpts("media", map[string]string{"app": "jellyfin"}))
	if hs.rec.App != "jellyfin" || hs.tag != "jellyfin" || hs.rec.portList() != "tcp 8096" {
		t.Fatalf("bound: app %q tag %q ports %q", hs.rec.App, hs.tag, hs.rec.portList())
	}
	hs.Release()
	// Bound once; it can't change app again.
	_, err := prepareHost(shareOpts("media", map[string]string{"app": "custom"}))
	wantCode(t, err, "app-change")

	// Binding keeps the share's own ports when they fit the app: Jellyfin
	// on 7777 stays on 7777.
	hs = start(t, shareOpts("lan", map[string]string{"tcp": "7777", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	hs = start(t, shareOpts("lan", map[string]string{"app": "jellyfin"}))
	if hs.rec.App != "jellyfin" || hs.rec.portList() != "tcp 7777" {
		t.Fatalf("bound with its own port: app %q ports %q", hs.rec.App, hs.rec.portList())
	}
	hs.Release()

	// Binding that would reach friends on a new port asks first: a port
	// flag that moves it...
	hs = start(t, shareOpts("lan2", map[string]string{"tcp": "7777", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	_, err = prepareHost(shareOpts("lan2", map[string]string{"app": "jellyfin", "tcp": "8096"}))
	wantCode(t, err, "audience-change")
	// ...or ports that don't fit the app, so its defaults would apply.
	hs = start(t, shareOpts("lan3", map[string]string{"tcp": "7777,7778", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	_, err = prepareHost(shareOpts("lan3", map[string]string{"app": "jellyfin"}))
	wantCode(t, err, "audience-change")
	for _, n := range []string{"lan2", "lan3"} {
		if rec, _ := readRecord(filepath.Join(shareDir(n), "share.json")); rec.App != "custom" {
			t.Errorf("%s: a refused binding changed the record: %+v", n, rec)
		}
	}
}

func TestLegacyHostTagsAndDefaults(t *testing.T) {
	useConfigDir(t)
	oldDefaultIdentity(t)
	hs := start(t, shareOpts("", nil))
	if hs.tag != "" || !hs.fikaDefaults || hs.rec.portList() != "tcp 6969, udp 25565" {
		t.Fatalf("plain host: tag %q fikaDefaults %v ports %q", hs.tag, hs.fikaDefaults, hs.rec.portList())
	}
	hs.Release()

	// Only -tcp: no UDP any more. Ports given by hand tag the invite
	// custom, so a friend's potato doesn't put them in the SPT launcher.
	hs = start(t, shareOpts("", map[string]string{"tcp": "7777"}))
	if hs.rec.portList() != "tcp 7777" || hs.fikaDefaults || hs.tag != "custom" {
		t.Fatalf("-tcp only: %q fikaDefaults %v tag %q", hs.rec.portList(), hs.fikaDefaults, hs.tag)
	}
	hs.Release()
	// Even when they happen to be the default ports.
	hs = start(t, shareOpts("", map[string]string{"tcp": defaultTCP, "udp": defaultUDP}))
	if hs.tag != "custom" || hs.fikaDefaults {
		t.Fatalf("explicit default ports: tag %q fikaDefaults %v", hs.tag, hs.fikaDefaults)
	}
	hs.Release()

	// -app custom on the default identity tags the invite.
	hs = start(t, shareOpts("", map[string]string{"app": "custom", "udp": "7777"}))
	if hs.share != "" || hs.tag != "custom" || hs.rec.portList() != "udp 7777" {
		t.Fatalf("-app custom: share %q tag %q ports %q", hs.share, hs.tag, hs.rec.portList())
	}
	hs.Release()
}

func appInvite(t *testing.T, app string, tcp, udp []uint16) invite.Invite {
	t.Helper()
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	inv, err := invite.Parse(invite.Format(ci.Addr(), app, tcp, udp, 0))
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestLinkRefusesDamagedTaggedInvite(t *testing.T) {
	good := invite.Format(appInvite(t, "", nil, []uint16{1}).Addr, "factorio", nil, []uint16{34197}, 0)
	damaged, _, _ := strings.Cut(good, "&tcp=")
	inv, err := invite.Parse(damaged + "&tcp=&udp=99999")
	if err != nil || !inv.Tagged || inv.HasPorts {
		t.Fatalf("damaged invite parsed as %+v, %v", inv, err)
	}
	// The link handler refuses it before asking to join. (The plan itself
	// is tested in package joinplan.)
	calls := stubJoin(t, nil)
	var out strings.Builder
	err = runLink(t.Context(), []string{damaged + "&tcp=&udp=99999"}, strings.NewReader("\n"), &out)
	if !errors.Is(err, errShown) || len(*calls) != 0 || !strings.Contains(out.String(), "fresh invite") {
		t.Fatalf("link: err %v, joins %d, output:\n%s", err, len(*calls), out.String())
	}
	// An Enter typed before the error doesn't close the window at once.
	pr, pw := io.Pipe()
	stale := io.MultiReader(strings.NewReader("\n"), pr) // typed before the error appears
	done := make(chan struct{})
	go func() {
		defer close(done)
		runLink(t.Context(), []string{damaged + "&tcp=&udp=99999"}, stale, io.Discard)
	}()
	select {
	case <-done:
		t.Fatal("an Enter typed before the error closed the window")
	case <-time.After(2 * staleInput):
	}
	io.WriteString(pw, "\n")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Enter didn't close the window")
	}
	pw.Close()

	// A clicked link can't take flags, so it doesn't suggest them; join can.
	if strings.Contains(out.String(), "-tcp") {
		t.Errorf("link suggests flags:\n%s", out.String())
	}
	err = runJoin(t.Context(), []string{"-key-file", "", damaged + "&tcp=&udp=99999"})
	if !errors.Is(err, joinplan.ErrDamaged) || !strings.Contains(err.Error(), "-tcp and -udp") {
		t.Errorf("join: %v", err)
	}
	// So does an invite that shares nothing.
	empty := invite.Format(appInvite(t, "", nil, []uint16{1}).Addr, "custom", nil, nil, 0)
	err = runJoin(t.Context(), []string{"-key-file", "", empty})
	if !errors.Is(err, joinplan.ErrNoPorts) || !strings.Contains(err.Error(), "-tcp and -udp") {
		t.Errorf("join with no ports: %v", err)
	}
}

func TestLinkPreviewShowsTheApp(t *testing.T) {
	inv := appInvite(t, "factorio", nil, []uint16{34197})
	link := invite.Format(inv.Addr, "factorio", nil, []uint16{34197}, 0)
	stubJoin(t, nil)
	var out strings.Builder
	if err := runLink(t.Context(), []string{link}, strings.NewReader("n\n"), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"app:     Factorio", "ports:   TCP none, UDP 34197", "then:    connect Factorio to 127.0.0.1:34197"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("preview lacks %q:\n%s", want, out.String())
		}
	}
}

// captureStdout returns what fn prints.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	w.Close()
	os.Stdout = old
	return <-done
}

func TestOfferSkipsSPTForOtherApps(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for app, want := range map[string]string{
		"jellyfin":  "Open http://127.0.0.1:8096/ in your browser",
		"minecraft": "Address: 127.0.0.1:8096",
		"custom":    "TCP 127.0.0.1:8096",
	} {
		p, err := joinplan.Resolve(appInvite(t, app, []uint16{8096}, nil), defaultTCP, defaultUDP, map[string]bool{})
		if err != nil {
			t.Fatal(err)
		}
		got := captureStdout(t, func() { offer(ctx, os.Stdout, nil, p, lo, "auto", false) })
		if !strings.Contains(got, want) || strings.Contains(got, "launcher") {
			t.Errorf("%s: printed\n%s", app, got)
		}
	}
	// An untagged TCP invite still goes to the SPT launcher, as before.
	p, _ := joinplan.Resolve(appInvite(t, "", []uint16{6969}, nil), defaultTCP, defaultUDP, map[string]bool{})
	if got := captureStdout(t, func() { offer(ctx, os.Stdout, nil, p, lo, "off", true) }); !strings.Contains(got, "launcher") {
		t.Errorf("untagged: printed\n%s", got)
	}
}

func TestAppsCommand(t *testing.T) {
	var out strings.Builder
	if err := runAppsCmd(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"jellyfin", "Factorio", "Minecraft: Java Edition", "backend on TCP 6969, raid on UDP 25565", "custom"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("apps output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAppsJSON(t *testing.T) {
	var out strings.Builder
	if err := runAppsCmd([]string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var list appsList
	if err := json.Unmarshal([]byte(out.String()), &list); err != nil {
		t.Fatalf("%v:\n%s", err, out.String())
	}
	if list.Schema != listSchema || list.Catalog == "" || list.Catalog != apps.Revision() || len(list.Apps) != len(apps.All()) {
		t.Fatalf("schema %d, catalog %q, %d apps", list.Schema, list.Catalog, len(list.Apps))
	}
	for i, p := range apps.All() {
		got := list.Apps[i]
		if got.ID != p.ID || got.Name != p.Name || got.Action.Kind != p.Action.Kind || len(got.Endpoints) != len(p.Endpoints) || got.Status != p.Status {
			t.Errorf("app %d: %+v, want %+v", i, got, p)
		}
	}
}

// keysOf lists a JSON object's keys, sorted and comma-separated.
func keysOf(m map[string]any) string {
	return strings.Join(slices.Sorted(maps.Keys(m)), ",")
}

// The field names of `potato apps -json` are a published contract
// (schema 1), and so are the catalog's own tags: pin them.
func TestAppsJSONKeys(t *testing.T) {
	var out strings.Builder
	if err := runAppsCmd([]string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatal(err)
	}
	if got := keysOf(raw); got != "apps,catalog,schema" {
		t.Errorf("top-level keys: %s", got)
	}
	for _, a := range raw["apps"].([]any) {
		app := a.(map[string]any)
		if got := keysOf(app); got != "action,edition,endpoints,friend,host,id,name,primary,reference,status" {
			t.Errorf("app keys: %s", got)
		}
		action := app["action"].(map[string]any)
		if got := keysOf(action); got != "kind" && got != "kind,path" && got != "kind,launch" {
			t.Errorf("action keys: %s", got)
		}
		if l, ok := action["launch"].(map[string]any); ok {
			if got := keysOf(l); got != "args,executable" {
				t.Errorf("launch keys: %s", got)
			}
		}
		for _, e := range app["endpoints"].([]any) {
			if got := keysOf(e.(map[string]any)); got != "name,port,proto" {
				t.Errorf("endpoint keys: %s", got)
			}
		}
	}
}

// An app this potato doesn't know (from a newer potato, say) gets no
// exemption: added ports still need -keep-guests.
func TestUnknownAppPortsNeedDecision(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("future", map[string]string{"tcp": "7000", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	path := filepath.Join(shareDir("future"), "share.json")
	rec, err := readRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	rec.App = "unknown-game"
	if err := saveRecord(path, rec); err != nil {
		t.Fatal(err)
	}
	_, err = prepareHost(shareOpts("future", map[string]string{"tcp": "7000,22"}))
	wantCode(t, err, "audience-change")
}
