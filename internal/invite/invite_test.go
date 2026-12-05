package invite

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func testAddr(t *testing.T) tailcat.Addr {
	t.Helper()
	ci := tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()},
		RegionID:     tailcfg.DERPRegionID(1),
		PresharedKey: tailcat.NewPresharedKey(),
	}
	return ci.Addr()
}

func TestRoundTrip(t *testing.T) {
	addr := testAddr(t)
	link := Format(addr, "", []uint16{6969}, []uint16{25565, 25566}, 0)
	cases := map[string]string{
		"link":       link,
		"whitespace": "  " + link + "\r\n",
		"in message": "hey join my tarkov server: " + link + " see you in a bit",
		"trailing .": "join: " + link + ".",
		"in parens":  "(" + link + ")",
		"markdown":   "<" + link + ">",
	}
	for name, in := range cases {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("%s: Parse: %v", name, err)
			continue
		}
		if got.Addr != addr || got.Version != Version || !got.HasPorts ||
			!slices.Equal(got.TCP, []uint16{6969}) || !slices.Equal(got.UDP, []uint16{25565, 25566}) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestBareAddress(t *testing.T) {
	addr := testAddr(t)
	cases := map[string]string{
		"bare":        string(addr),
		"bare in msg": "code is " + string(addr) + ".",
		"trailing --": "code is " + string(addr) + "-- see you",
		"decoy word":  "tcpdumpinglotsofpackets lol, code: " + string(addr),
		"v0 link":     prefix + string(addr),
	}
	for name, in := range cases {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("%s: Parse: %v", name, err)
			continue
		}
		if got.Addr != addr || got.HasPorts {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestNoUDP(t *testing.T) {
	got, err := Parse(Format(testAddr(t), "", []uint16{6969}, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasPorts || len(got.UDP) != 0 || !slices.Equal(got.TCP, []uint16{6969}) {
		t.Fatalf("got %+v", got)
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{
		"", "hello", "potato://join/", "potato://join/tcAAAAAAAAAAAAAAAAAAAAAA",
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
	_, err := Parse(prefix + string(testAddr(t)) + "?v=2")
	if !errors.Is(err, ErrTooNew) {
		t.Errorf("future version: err = %v, want ErrTooNew", err)
	}
}

// Chat and mail clients mangle links in many ways. As long as the address
// survives, the invite must parse; ports are recovered where possible.
func TestMangledLinks(t *testing.T) {
	addr := testAddr(t)
	link := Format(addr, "", []uint16{6969}, []uint16{25565}, 0)
	ports := map[string]string{
		"trailing ?":    "can you join " + link + "?",
		"trailing --":   link + "--see you",
		"ellipsis":      link + "…",
		"html escaped":  strings.ReplaceAll(link, "&", "&amp;"),
		"quote + paren": `("` + link + `")`,
	}
	for name, in := range ports {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Addr != addr || !got.HasPorts || !slices.Equal(got.TCP, []uint16{6969}) || !slices.Equal(got.UDP, []uint16{25565}) {
			t.Errorf("%s: got %+v", name, got)
		}
	}

	// Unrecoverable options: the address still works, with a warning.
	for name, in := range map[string]string{
		"bad version":   prefix + string(addr) + "?v=x",
		"zero version":  prefix + string(addr) + "?v=0",
		"port too big":  prefix + string(addr) + "?v=1&tcp=99999",
		"bad separator": prefix + string(addr) + "?v=1;tcp=6969",
	} {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Addr != addr || got.HasPorts || got.Warning == "" {
			t.Errorf("%s: got %+v, want address only with a warning", name, got)
		}
	}
}

func TestBrokenLinkFallsBackToBareAddress(t *testing.T) {
	addr := testAddr(t)
	got, err := Parse("potato://join/ (oops) code: " + string(addr))
	if err != nil {
		t.Fatal(err)
	}
	if got.Addr != addr || got.Warning == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestParsePorts(t *testing.T) {
	got, err := ParsePorts(" 6969, 25565 ,")
	if err != nil || !slices.Equal(got, []uint16{6969, 25565}) {
		t.Fatalf("ParsePorts = %v, %v", got, err)
	}
	for _, bad := range []string{"0", "70000", "abc"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Errorf("ParsePorts(%q) succeeded", bad)
		}
	}
	if got, err := ParsePorts(""); err != nil || len(got) != 0 {
		t.Errorf(`ParsePorts("") = %v, %v`, got, err)
	}
}

func TestParsePortsDedupesKeepingOrder(t *testing.T) {
	got, err := ParsePorts("7000,6969,7000,6969,25565")
	if err != nil || !slices.Equal(got, []uint16{7000, 6969, 25565}) {
		t.Fatalf("ParsePorts = %v, %v", got, err)
	}
	// Repeats inside an invite are collapsed the same way.
	inv, err := Parse(prefix + string(testAddr(t)) + "?v=1&tcp=6969,6969&udp=6969,6969")
	if err != nil || !slices.Equal(inv.TCP, []uint16{6969}) || !slices.Equal(inv.UDP, []uint16{6969}) {
		t.Fatalf("invite ports = %v / %v, %v (TCP and UDP may share a number)", inv.TCP, inv.UDP, err)
	}
}

func TestBackendPort(t *testing.T) {
	addr := testAddr(t)
	// Backend second in the list: written and read back.
	link := Format(addr, "", []uint16{8080, 6969}, []uint16{25565}, 6969)
	if !strings.Contains(link, "backend=6969") {
		t.Fatalf("backend not in %q", link)
	}
	inv, err := Parse(link + ".")
	if err != nil || inv.Backend != 6969 || inv.BackendPort(inv.TCP) != 6969 {
		t.Fatalf("parsed %+v, %v", inv, err)
	}
	// If the friend overrides -tcp without the backend, fall back to the first.
	if p := inv.BackendPort([]uint16{9000}); p != 9000 {
		t.Fatalf("BackendPort fallback = %d", p)
	}
	// Backend first: nothing extra in the invite; older invites behave the same.
	if l := Format(addr, "", []uint16{6969, 8080}, nil, 6969); strings.Contains(l, "backend") {
		t.Fatalf("redundant backend in %q", l)
	}
	old, _ := Parse(Format(addr, "", []uint16{8080, 6969}, nil, 0))
	if old.BackendPort(old.TCP) != 8080 {
		t.Fatal("invite without backend should use the first TCP port")
	}
	// A backend that isn't shared is ignored with a warning, not fatal.
	bad, err := Parse(prefix + string(addr) + "?v=1&tcp=8080&udp=&backend=6969")
	if err != nil || bad.Backend != 0 || bad.Warning == "" || bad.BackendPort(bad.TCP) != 8080 {
		t.Fatalf("bad backend: %+v, %v", bad, err)
	}
}

func TestAppTag(t *testing.T) {
	addr := testAddr(t)
	link := Format(addr, "jellyfin", []uint16{8096}, nil, 0)
	if !strings.Contains(link, "?v=1&app=jellyfin&tcp=8096&udp=") {
		t.Fatalf("link = %q: app should follow v", link)
	}
	inv, err := Parse("watch with me: " + link + ".")
	if err != nil || inv.App != "jellyfin" || !inv.Tagged || !inv.HasPorts || inv.Warning != "" {
		t.Fatalf("Parse = %+v, %v", inv, err)
	}
	if untagged, _ := Parse(Format(addr, "", []uint16{6969}, nil, 0)); untagged.Tagged || untagged.App != "" {
		t.Fatalf("untagged invite read as tagged: %+v", untagged)
	}

	// A damaged tag is dropped, but the invite stays tagged.
	inv, err = Parse(prefix + string(addr) + "?v=1&app=Jelly%20fin&tcp=8096&udp=")
	if err != nil || !inv.Tagged || inv.App != "" || inv.Warning == "" || !inv.HasPorts {
		t.Fatalf("bad tag: %+v, %v", inv, err)
	}
	// Tagged, with its ports lost: Tagged survives so the caller can
	// refuse rather than fall back to the untagged defaults.
	for _, s := range []string{
		prefix + string(addr) + "?v=1&app=factorio",
		prefix + string(addr) + "?v=1&app=factorio&tcp=&udp=99999",
		prefix + string(addr) + "?v=1&app=factorio&tcp=%zz",
	} {
		inv, err := Parse(s)
		if err != nil || !inv.Tagged || inv.HasPorts {
			t.Errorf("%q: %+v, %v", s, inv, err)
		}
	}
}

func TestFormatRejectsBadApp(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Format accepted an invalid app ID")
		}
	}()
	Format(testAddr(t), "Bad App", []uint16{1}, nil, 0)
}

func TestQueryAfterBareAddress(t *testing.T) {
	addr := testAddr(t)
	link := Format(addr, "jellyfin", []uint16{8096}, nil, 0)
	for _, s := range []string{
		strings.TrimPrefix(link, prefix),                         // prefix lost
		"Potato://join/" + strings.TrimPrefix(link, prefix),      // capitalised scheme
		"join: " + strings.TrimPrefix(link, prefix) + " see you", // in a message
	} {
		inv, err := Parse(s)
		if err != nil || inv.App != "jellyfin" || !inv.Tagged || !inv.HasPorts || inv.TCP[0] != 8096 {
			t.Errorf("%q: %+v, %v", s, inv, err)
		}
	}
	// A bare address with no options is unchanged.
	if inv, err := Parse(string(addr)); err != nil || inv.Tagged || inv.HasPorts || inv.Warning != "" {
		t.Errorf("bare address: %+v, %v", inv, err)
	}
}

func TestCutShortInviteWarns(t *testing.T) {
	addr := testAddr(t)
	for _, tail := range []string{"?v=1", "?v=1&", "?v=1&ap", "?v=1&app=fika&tcp=6969", "?v=1&app=fika&tcp=6969&ud", "?v=1&app=fika&tcp=6969&udp", "?v=1&app=fika&tcp&udp=", "?v=1&app=factorio&tcp="} {
		inv, err := Parse(prefix + string(addr) + tail)
		if err != nil || inv.HasPorts || !strings.Contains(inv.Warning, "missing") {
			t.Errorf("%q: %+v, %v", tail, inv, err)
		}
	}
}

func TestBrokenLinkBeforeValidLink(t *testing.T) {
	addr := testAddr(t)
	link := Format(addr, "jellyfin", []uint16{8096}, nil, 0)

	// A placeholder/broken link before a valid link must not strip the
	// later link's app tag and ports.
	inv, err := Parse("use potato://join/tc... -> " + link)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if inv.Addr != addr || inv.App != "jellyfin" || !inv.Tagged || !inv.HasPorts || !slices.Equal(inv.TCP, []uint16{8096}) || inv.Warning == "" {
		t.Fatalf("got %+v, want jellyfin invite with warning", inv)
	}

	// A broken link before a newer-version link must still fail ErrTooNew.
	if _, err := Parse("oops potato://join/tcBAD use " + prefix + string(addr) + "?v=2&app=newapp&tcp=9999&udp="); !errors.Is(err, ErrTooNew) {
		t.Fatalf("v2 after broken link: got %v, want ErrTooNew", err)
	}

	// A broken link before a capitalised/prefix-stripped link keeps its
	// query options too.
	capLink := "Potato://join/" + strings.TrimPrefix(link, prefix)
	inv, err = Parse("potato://join/ (oops) use " + capLink)
	if err != nil {
		t.Fatalf("capitalised after broken link: %v", err)
	}
	if inv.Addr != addr || inv.App != "jellyfin" || !inv.Tagged || !inv.HasPorts || !slices.Equal(inv.TCP, []uint16{8096}) || inv.Warning == "" {
		t.Fatalf("capitalised after broken link: got %+v", inv)
	}
}
