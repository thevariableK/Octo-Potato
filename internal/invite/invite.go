// Package invite encodes and decodes the join links friends send each other.
//
// An invite is a tailcat address wrapped in a potato:// URI so it can be
// registered as a one-click link handler. The query carries the format
// version and the ports the host shares, so friends never have to match
// custom ports by hand:
//
//	potato://join/tcAAEC...?v=1&tcp=6969&udp=25565
//
// Parse is deliberately forgiving: people paste invites out of chat messages,
// so it accepts the URI, the bare tailcat address, or either one buried in
// surrounding text. A bare address carries no ports; callers fall back to
// their defaults.
package invite

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tailscale/tailcat"
)

// Scheme is the URI scheme used for invite links.
const Scheme = "potato"

// Version is the invite format this build writes and the newest it reads.
const Version = 1

const prefix = Scheme + "://join/"

// Invite is a parsed join link.
type Invite struct {
	Addr tailcat.Addr
	// Version is the invite format version; 0 for a bare tailcat address.
	Version int
	// TCP and UDP are the ports the host shares. HasPorts reports whether
	// the invite specified them at all.
	TCP, UDP []uint16
	HasPorts bool
}

var (
	// tcToken matches a tailcat address: "tc" followed by unpadded base64url.
	tcToken = regexp.MustCompile(`\btc[A-Za-z0-9_-]{16,}`)
	// linkToken matches a potato:// link up to whitespace or common
	// closing punctuation from chat formatting.
	linkToken = regexp.MustCompile(regexp.QuoteMeta(prefix) + `[^\s<>"'` + "`" + `]*`)
)

// Format returns the invite link for a tailcat address and its shared ports.
func Format(addr tailcat.Addr, tcp, udp []uint16) string {
	q := "v=" + strconv.Itoa(Version)
	q += "&tcp=" + joinPorts(tcp)
	q += "&udp=" + joinPorts(udp)
	return prefix + string(addr) + "?" + q
}

func joinPorts(p []uint16) string {
	s := make([]string, len(p))
	for i, x := range p {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

// ParsePorts parses a comma-separated port list. Empty input is an empty list.
func ParsePorts(s string) ([]uint16, error) {
	var out []uint16
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.ParseUint(f, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid port %q", f)
		}
		out = append(out, uint16(n))
	}
	return out, nil
}

// ErrNoInvite is returned when the input contains no tailcat address.
var ErrNoInvite = errors.New("no invite found: expected potato://join/tc... or a tc... address")

// Parse extracts and validates an invite from s.
func Parse(s string) (Invite, error) {
	if link := linkToken.FindString(s); link != "" {
		return parseLink(link)
	}
	addr, err := findAddr(s)
	if err != nil {
		return Invite{}, err
	}
	return Invite{Addr: addr}, nil
}

func parseLink(link string) (Invite, error) {
	rest := strings.TrimPrefix(link, prefix)
	addrPart, query, _ := strings.Cut(rest, "?")
	addr, err := findAddr(addrPart)
	if err != nil {
		return Invite{}, err
	}
	inv := Invite{Addr: addr}
	if query == "" {
		return inv, nil
	}
	// Chat clients sometimes append punctuation after a link.
	query = strings.TrimRight(query, ".,;:!)]}")
	q, err := url.ParseQuery(query)
	if err != nil {
		return Invite{}, fmt.Errorf("invalid invite options: %w", err)
	}
	if v := q.Get("v"); v != "" {
		inv.Version, err = strconv.Atoi(v)
		if err != nil || inv.Version < 1 {
			return Invite{}, fmt.Errorf("invalid invite version %q", v)
		}
		if inv.Version > Version {
			return Invite{}, fmt.Errorf("this invite needs a newer potato (invite v%d, this build reads up to v%d); please update", inv.Version, Version)
		}
	}
	if q.Has("tcp") || q.Has("udp") {
		inv.HasPorts = true
		if inv.TCP, err = ParsePorts(q.Get("tcp")); err != nil {
			return Invite{}, fmt.Errorf("invite tcp ports: %w", err)
		}
		if inv.UDP, err = ParsePorts(q.Get("udp")); err != nil {
			return Invite{}, fmt.Errorf("invite udp ports: %w", err)
		}
	}
	return inv, nil
}

func findAddr(s string) (tailcat.Addr, error) {
	toks := tcToken.FindAllString(s, -1)
	if len(toks) == 0 {
		return "", ErrNoInvite
	}
	var firstErr error
	for _, tok := range toks {
		// '-' and '_' are base64url, so punctuation like "--" after a
		// pasted address gets swallowed into the match. Retry with them
		// peeled off one at a time (the address itself may end in one).
		for cand := tok; ; cand = cand[:len(cand)-1] {
			addr := tailcat.Addr(cand)
			_, err := tailcat.ParseAddr(addr)
			if err == nil {
				return addr, nil
			}
			if firstErr == nil {
				firstErr = err
			}
			if last := cand[len(cand)-1]; last != '-' && last != '_' {
				break
			}
		}
	}
	return "", firstErr
}
