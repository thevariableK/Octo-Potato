package invite

import (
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
	link := Format(addr)
	cases := map[string]string{
		"link":        link,
		"bare":        string(addr),
		"whitespace":  "  " + link + "\r\n",
		"in message":  "hey join my tarkov server: " + link + " see you in a bit",
		"bare in msg": "code is " + string(addr) + ".",
		"trailing --": "code is " + string(addr) + "-- see you",
		"decoy word":  "tcpdumpinglotsofpackets lol, code: " + string(addr),
	}
	for name, in := range cases {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("%s: Parse: %v", name, err)
			continue
		}
		if got != addr {
			t.Errorf("%s: got %q, want %q", name, got, addr)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{"", "hello", "potato://join/", "potato://join/tcAAAAAAAAAAAAAAAAAAAAAA"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
}
