package joinplan

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/invite"
)

var lo = netip.MustParseAddr("127.0.0.1")

func testInvite(t *testing.T, app string, tcp, udp []uint16) invite.Invite {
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

func resolve(t *testing.T, inv invite.Invite) Plan {
	t.Helper()
	p, err := Resolve(inv, invite.DefaultTCP, invite.DefaultUDP, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolve(t *testing.T) {
	p := resolve(t, testInvite(t, "", []uint16{6969}, []uint16{25565}))
	if p.Profile != nil || p.AppLabel() != "" || p.Then(lo) != "" {
		t.Fatalf("untagged: %+v", p)
	}

	p = resolve(t, testInvite(t, "jellyfin", []uint16{8096}, nil))
	if p.Profile == nil || p.Primary != 8096 || p.Then(lo) != "open http://127.0.0.1:8096/ in your browser" {
		t.Fatalf("jellyfin: %+v then %q", p, p.Then(lo))
	}
	if len(p.UDP) != 0 {
		t.Errorf("jellyfin opened UDP %v", p.UDP)
	}

	// A friend's override that still fits moves the action with it.
	p, _ = Resolve(testInvite(t, "jellyfin", []uint16{8096}, nil), "8097", invite.DefaultUDP, map[string]bool{"tcp": true})
	if p.Profile == nil || p.Primary != 8097 {
		t.Errorf("override: profile %v primary %d", p.Profile != nil, p.Primary)
	}
	// One that doesn't fit gets plain addresses.
	p, _ = Resolve(testInvite(t, "fika", []uint16{6969}, []uint16{25565}), "6969,8080", invite.DefaultUDP, map[string]bool{"tcp": true})
	if p.Profile != nil || !strings.Contains(p.Note, "don't match") {
		t.Errorf("misfit: %+v", p)
	}

	p = resolve(t, testInvite(t, "custom", []uint16{7777}, nil))
	if p.Profile != nil || p.AppLabel() != "custom ports" || !strings.Contains(p.Then(lo), "addresses") {
		t.Errorf("custom: %+v", p)
	}
	p = resolve(t, testInvite(t, "unknown-game", nil, []uint16{19132}))
	if p.Profile != nil || p.AppLabel() != "unknown-game" || !strings.Contains(p.Note, "doesn't know") {
		t.Errorf("unknown app: %+v", p)
	}
	if n := p.Notes(); len(n) != 1 || n[0] != p.Note {
		t.Errorf("notes: %q", n)
	}
}

func TestDamagedTaggedInvite(t *testing.T) {
	good := invite.Format(testInvite(t, "", nil, []uint16{1}).Addr, "factorio", nil, []uint16{34197}, 0)
	damaged, _, _ := strings.Cut(good, "&tcp=")
	inv, err := invite.Parse(damaged + "&tcp=&udp=99999")
	if err != nil || !inv.Tagged || inv.HasPorts {
		t.Fatalf("damaged invite parsed as %+v, %v", inv, err)
	}
	for _, set := range []map[string]bool{nil, {}} {
		_, err = Resolve(inv, invite.DefaultTCP, invite.DefaultUDP, set)
		if !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "Factorio") {
			t.Fatalf("damaged tagged invite: %v", err)
		}
	}
	// Explicit ports work, and a left-out protocol stays empty instead of
	// getting Fika's default.
	p, err := Resolve(inv, invite.DefaultTCP, "34197", map[string]bool{"udp": true})
	if err != nil || len(p.TCP) != 0 || len(p.UDP) != 1 || p.Profile == nil {
		t.Fatalf("with -udp: %+v, %v", p, err)
	}
}

func TestNothingToForward(t *testing.T) {
	inv := testInvite(t, "custom", nil, nil) // tcp=&udp=: a share of nothing
	_, err := Resolve(inv, invite.DefaultTCP, invite.DefaultUDP, nil)
	if !errors.Is(err, ErrNoPorts) || !strings.Contains(err.Error(), "fresh invite") {
		t.Errorf("no ports: %v", err)
	}
	_, err = Resolve(testInvite(t, "", []uint16{6969}, nil), "", invite.DefaultUDP, map[string]bool{"tcp": true})
	if !errors.Is(err, ErrNoPorts) || !strings.Contains(err.Error(), "flags") {
		t.Errorf("flags cleared the ports: %v", err)
	}
}

func TestPortsFor(t *testing.T) {
	inv := []uint16{7000}
	got, _ := PortsFor("6969", false, inv, true)
	if !slices.Equal(got, inv) {
		t.Errorf("invite ports not used: %v", got)
	}
	got, _ = PortsFor("6969", true, inv, true)
	if !slices.Equal(got, []uint16{6969}) {
		t.Errorf("explicit flag not honored: %v", got)
	}
	got, _ = PortsFor("6969", false, nil, false)
	if !slices.Equal(got, []uint16{6969}) {
		t.Errorf("default not used for portless invite: %v", got)
	}
	got, _ = PortsFor("25565", false, nil, true)
	if len(got) != 0 {
		t.Errorf("invite sharing no UDP should forward none, got %v", got)
	}
}

func TestPreview(t *testing.T) {
	inv := testInvite(t, "factorio", nil, []uint16{34197})
	var out strings.Builder
	resolve(t, inv).Preview(&out, lo)
	for _, want := range []string{
		"host ID: " + HostID(inv.Addr),
		"app:     Factorio",
		"ports:   TCP none, UDP 34197 on 127.0.0.1",
		"then:    connect Factorio to 127.0.0.1:34197",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("preview lacks %q:\n%s", want, out.String())
		}
	}
	if HostID(inv.Addr) == "?" {
		t.Error("no host ID for a valid invite")
	}
}

func TestAccess(t *testing.T) {
	bare := testInvite(t, "", nil, nil)
	bare.TCP, bare.UDP, bare.HasPorts = nil, nil, false // an invite from before ports were carried
	for name, tc := range map[string]struct {
		inv         invite.Invite
		label, text string
	}{
		"fika":         {testInvite(t, "fika", []uint16{6969}, []uint16{25565}), "SPT launcher address", "127.0.0.1:6969"},
		"jellyfin":     {testInvite(t, "jellyfin", []uint16{8096}, nil), "Browser address", "http://127.0.0.1:8096/"},
		"selftest":     {testInvite(t, "selftest", []uint16{50101}, []uint16{50102}), "Test page (browser)", "http://127.0.0.1:50101/"},
		"factorio":     {testInvite(t, "factorio", nil, []uint16{34197}), "Factorio address", "127.0.0.1:34197"},
		"custom":       {testInvite(t, "custom", []uint16{7777}, []uint16{7778}), "Addresses", "TCP 127.0.0.1:7777, UDP 127.0.0.1:7778"},
		"custom one":   {testInvite(t, "custom", []uint16{7777}, nil), "TCP address", "127.0.0.1:7777"},
		"unknown app":  {testInvite(t, "unknown-game", nil, []uint16{19132}), "UDP address", "127.0.0.1:19132"},
		"untagged":     {testInvite(t, "", []uint16{7000, 6969}, nil), "Launcher address", "127.0.0.1:7000"},
		"untagged udp": {testInvite(t, "", nil, []uint16{25565}), "UDP address", "127.0.0.1:25565"},
		"no ports":     {bare, "Launcher address", "127.0.0.1:6969"},
	} {
		a := resolve(t, tc.inv).Access(lo)
		if a.Label != tc.label || a.Text != tc.text {
			t.Errorf("%s: got %q %q, want %q %q", name, a.Label, a.Text, tc.label, tc.text)
		}
		if tc.inv.App != "" && a.Help == "" {
			t.Errorf("%s: no directions", name)
		}
	}
}

func TestSelfTestPlan(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	p := resolve(t, testInvite(t, "selftest", []uint16{50101}, []uint16{50102}))
	if !p.IsSelfTest() || p.Primary != 50101 || p.AppLabel() != "Connection test" {
		t.Fatalf("unexpected selftest plan: %+v", p)
	}
	if !strings.Contains(p.Then(lo), "http://127.0.0.1:50101/") {
		t.Errorf("Then = %q", p.Then(lo))
	}

	// Mismatched port shape falls back to plain addresses with a note.
	bad := resolve(t, testInvite(t, "selftest", []uint16{50101}, nil))
	if bad.IsSelfTest() || bad.Primary != 0 || bad.Note == "" {
		t.Fatalf("mismatched selftest plan: %+v", bad)
	}
	if a := bad.Access(lo); a.Label != "TCP address" {
		t.Errorf("mismatched access = %+v", a)
	}
}
