package invite

import (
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
	link := Format(addr, []uint16{6969}, []uint16{25565, 25566})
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
	got, err := Parse(Format(testAddr(t), []uint16{6969}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasPorts || len(got.UDP) != 0 || !slices.Equal(got.TCP, []uint16{6969}) {
		t.Fatalf("got %+v", got)
	}
}

func TestParseRejects(t *testing.T) {
	addr := string(testAddr(t))
	for _, in := range []string{
		"", "hello", "potato://join/", "potato://join/tcAAAAAAAAAAAAAAAAAAAAAA",
		prefix + addr + "?v=0",
		prefix + addr + "?v=x",
		prefix + addr + "?v=1&tcp=99999",
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
	_, err := Parse(prefix + addr + "?v=2")
	if err == nil || !strings.Contains(err.Error(), "newer potato") {
		t.Errorf("future version: err = %v, want 'newer potato'", err)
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
