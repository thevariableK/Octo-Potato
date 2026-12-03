package main

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/invite"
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

	// Binding that would reach friends on a new port asks first.
	hs = start(t, shareOpts("lan", map[string]string{"tcp": "7777", "udp": ""}))
	addGuest(t, hs)
	hs.Release()
	_, err = prepareHost(shareOpts("lan", map[string]string{"app": "jellyfin"}))
	wantCode(t, err, "audience-change")
	if rec, _ := readRecord(filepath.Join(shareDir("lan"), "share.json")); rec.App != "custom" {
		t.Errorf("a refused binding changed the record: %+v", rec)
	}
}

func TestLegacyHostTagsAndDefaults(t *testing.T) {
	useConfigDir(t)
	hs := start(t, shareOpts("", nil))
	if hs.tag != "" || !hs.fikaDefaults || hs.rec.portList() != "tcp 6969, udp 25565" {
		t.Fatalf("plain host: tag %q fikaDefaults %v ports %q", hs.tag, hs.fikaDefaults, hs.rec.portList())
	}
	hs.Release()

	// Only -tcp: no UDP any more.
	hs = start(t, shareOpts("", map[string]string{"tcp": "7777"}))
	if hs.rec.portList() != "tcp 7777" || hs.fikaDefaults || hs.tag != "" {
		t.Fatalf("-tcp only: %q fikaDefaults %v tag %q", hs.rec.portList(), hs.fikaDefaults, hs.tag)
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

func TestPlanJoin(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	none := map[string]bool{}

	p, err := planJoin(appInvite(t, "", []uint16{6969}, []uint16{25565}), defaultTCP, defaultUDP, none)
	if err != nil || p.profile != nil || p.appLabel() != "" || p.then(lo) != "" {
		t.Fatalf("untagged: %+v %v", p, err)
	}

	p, err = planJoin(appInvite(t, "jellyfin", []uint16{8096}, nil), defaultTCP, defaultUDP, none)
	if err != nil || p.profile == nil || p.primary != 8096 || p.then(lo) != "open http://127.0.0.1:8096/ in your browser" {
		t.Fatalf("jellyfin: %+v %v then %q", p, err, p.then(lo))
	}
	if len(p.udp) != 0 {
		t.Errorf("jellyfin opened UDP %v", p.udp)
	}

	// A friend's override that still fits moves the action with it.
	p, _ = planJoin(appInvite(t, "jellyfin", []uint16{8096}, nil), "8097", defaultUDP, map[string]bool{"tcp": true})
	if p.profile == nil || p.primary != 8097 {
		t.Errorf("override: profile %v primary %d", p.profile != nil, p.primary)
	}
	// One that doesn't fit gets plain addresses.
	p, _ = planJoin(appInvite(t, "fika", []uint16{6969}, []uint16{25565}), "6969,8080", defaultUDP, map[string]bool{"tcp": true})
	if p.profile != nil || !strings.Contains(p.note, "don't match") {
		t.Errorf("misfit: %+v", p)
	}

	p, _ = planJoin(appInvite(t, "custom", []uint16{7777}, nil), defaultTCP, defaultUDP, none)
	if p.profile != nil || p.appLabel() != "custom ports" || !strings.Contains(p.then(lo), "addresses") {
		t.Errorf("custom: %+v", p)
	}
	p, _ = planJoin(appInvite(t, "minecraft", nil, []uint16{19132}), defaultTCP, defaultUDP, none)
	if p.profile != nil || p.appLabel() != "minecraft" || !strings.Contains(p.note, "doesn't know") {
		t.Errorf("unknown app: %+v", p)
	}
}

func TestDamagedTaggedInvite(t *testing.T) {
	good := invite.Format(appInvite(t, "", nil, []uint16{1}).Addr, "factorio", nil, []uint16{34197}, 0)
	damaged, _, _ := strings.Cut(good, "&tcp=")
	inv, err := invite.Parse(damaged + "&tcp=&udp=99999")
	if err != nil || !inv.Tagged || inv.HasPorts {
		t.Fatalf("damaged invite parsed as %+v, %v", inv, err)
	}
	_, err = planJoin(inv, defaultTCP, defaultUDP, map[string]bool{})
	if !errors.Is(err, errDamagedTagged) || !strings.Contains(err.Error(), "Factorio") {
		t.Fatalf("damaged tagged invite: %v", err)
	}
	// Explicit ports work, and a left-out protocol stays empty instead of
	// getting Fika's default.
	p, err := planJoin(inv, defaultTCP, "34197", map[string]bool{"udp": true})
	if err != nil || len(p.tcp) != 0 || len(p.udp) != 1 || p.profile == nil {
		t.Fatalf("with -udp: %+v, %v", p, err)
	}

	// The link handler refuses it before asking to join.
	calls := stubJoin(t, nil)
	var out strings.Builder
	err = runLink(t.Context(), []string{damaged + "&tcp=&udp=99999"}, strings.NewReader("\n"), &out)
	if !errors.Is(err, errShown) || len(*calls) != 0 || !strings.Contains(out.String(), "fresh invite") {
		t.Fatalf("link: err %v, joins %d, output:\n%s", err, len(*calls), out.String())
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
		"jellyfin": "Open http://127.0.0.1:8096/ in your browser",
		"custom":   "TCP 127.0.0.1:8096",
	} {
		p, err := planJoin(appInvite(t, app, []uint16{8096}, nil), defaultTCP, defaultUDP, map[string]bool{})
		if err != nil {
			t.Fatal(err)
		}
		got := captureStdout(t, func() { p.offer(ctx, lo, "auto", false) })
		if !strings.Contains(got, want) || strings.Contains(got, "launcher") {
			t.Errorf("%s: printed\n%s", app, got)
		}
	}
	// An untagged TCP invite still goes to the SPT launcher, as before.
	p, _ := planJoin(appInvite(t, "", []uint16{6969}, nil), defaultTCP, defaultUDP, map[string]bool{})
	if got := captureStdout(t, func() { p.offer(ctx, lo, "off", true) }); !strings.Contains(got, "launcher") {
		t.Errorf("untagged: printed\n%s", got)
	}
}

func TestAppsCommand(t *testing.T) {
	var out strings.Builder
	if err := runAppsCmd(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"jellyfin", "Factorio", "backend on TCP 6969, raid on UDP 25565", "custom"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("apps output lacks %q:\n%s", want, out.String())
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
	rec.App = "minecraft"
	if err := saveRecord(path, rec); err != nil {
		t.Fatal(err)
	}
	_, err = prepareHost(shareOpts("future", map[string]string{"tcp": "7000,22"}))
	wantCode(t, err, "audience-change")
}
