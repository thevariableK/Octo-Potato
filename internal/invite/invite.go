// Package invite encodes and decodes the join links friends send each other.
//
// An invite is a tailcat address wrapped in a potato:// URI so it can be
// registered as a one-click link handler. The query carries the format
// version and the ports the host shares, so friends never have to match
// custom ports by hand:
//
//	potato://join/tcAAEC...?v=1&app=jellyfin&tcp=8096&udp=
//
// The optional app tag names an application profile (see package apps).
// It only says how to present the ports; the friend's own potato decides
// what the ID means, and an unknown ID falls back to plain addresses.
// Invites without a tag come from older hosts and keep their old meaning.
//
// Parse is deliberately forgiving: people paste invites out of chat messages,
// so it accepts the URI, the bare tailcat address, or either one buried in
// surrounding text. A bare address carries no ports; callers fall back to
// their defaults.
package invite

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tailscale/tailcat"
)

// Scheme is the URI scheme used for invite links.
const Scheme = "potato"

// Version is the invite format this build writes and the newest it reads.
const Version = 1

const prefix = Scheme + "://join/"

// DefaultTCP and DefaultUDP are the ports an invite without a port list
// means: a bare address, or a link from before invites carried ports. They
// are those of the first test target, SPT/Tushonka + Fika, and plain
// `potato host` still shares them.
const (
	DefaultTCP = "6969"
	DefaultUDP = "25565"
)

// Invite is a parsed join link.
type Invite struct {
	Addr tailcat.Addr
	// Version is the invite format version; 0 for a bare tailcat address.
	Version int
	// TCP and UDP are the ports the host shares. HasPorts reports whether
	// the invite specified them at all.
	TCP, UDP []uint16
	HasPorts bool
	// Backend is the TCP port of the game's backend (what the launcher
	// connects to), when the host shares more than one TCP port; 0 means
	// the first TCP port. It is always one of TCP.
	Backend uint16
	// App is the application the host shares, when the invite names a
	// well-formed one. Tagged reports whether the invite carried an app tag
	// at all, even a damaged one: a tagged invite whose ports were lost
	// must not be taken for an old untagged one.
	App    string
	Tagged bool
	// Warning, if set, describes parts of the invite that were ignored.
	Warning string
}

// appRE is a well-formed application ID (the same rule as package apps).
var appRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// BackendPort returns the TCP port the launcher should use among tcp:
// the invite's Backend if it is in tcp, else tcp's first port (0 if none).
func (inv Invite) BackendPort(tcp []uint16) uint16 {
	if inv.Backend != 0 && slices.Contains(tcp, inv.Backend) {
		return inv.Backend
	}
	if len(tcp) > 0 {
		return tcp[0]
	}
	return 0
}

var (
	// tcToken matches a tailcat address: "tc" followed by unpadded base64url.
	tcToken = regexp.MustCompile(`\btc[A-Za-z0-9_-]{16,}`)
	// linkToken matches a potato:// link up to whitespace or common
	// closing punctuation from chat formatting.
	linkToken = regexp.MustCompile(regexp.QuoteMeta(prefix) + `[^\s<>"'` + "`" + `]*`)
)

// Format returns the invite link for a tailcat address and its shared
// ports. app, if not empty, tags the invite with an application ID; it
// must be well formed. backend names the game backend's TCP port; it is
// written only when it isn't simply the first TCP port (older potatos
// ignore it and use the first port).
func Format(addr tailcat.Addr, app string, tcp, udp []uint16, backend uint16) string {
	q := "v=" + strconv.Itoa(Version)
	if app != "" {
		if !appRE.MatchString(app) {
			panic(fmt.Sprintf("invite.Format: invalid app ID %q", app))
		}
		q += "&app=" + app
	}
	q += "&tcp=" + joinPorts(tcp)
	q += "&udp=" + joinPorts(udp)
	if backend != 0 && len(tcp) > 0 && backend != tcp[0] {
		q += "&backend=" + strconv.Itoa(int(backend))
	}
	return prefix + string(addr) + "?" + q
}

func joinPorts(p []uint16) string {
	s := make([]string, len(p))
	for i, x := range p {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

// ParsePorts parses a comma-separated port list. Empty input is an empty
// list. A repeated port is kept once, at its first position (order matters:
// the first TCP port is the launcher's default backend).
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
		if !slices.Contains(out, uint16(n)) {
			out = append(out, uint16(n))
		}
	}
	return out, nil
}

// ErrNoInvite is returned when the input contains no tailcat address.
var ErrNoInvite = errors.New("no invite found: expected potato://join/tc... or a tc... address")

// ErrTooNew is returned for invites written by a newer potato.
var ErrTooNew = errors.New("this invite needs a newer potato; please update")

// Parse extracts and validates an invite from s.
//
// Only a valid address is required. Damaged options (ports mangled by chat
// formatting, say) don't fail the parse: the invite comes back without
// ports (HasPorts false) and with Warning set, so the caller can fall back
// to defaults. A bad backend port only sets Warning; the ports still apply.
// The one hard failure besides a bad address is an invite from a newer
// version, whose meaning this build can't know.
func Parse(s string) (Invite, error) {
	if links := linkToken.FindAllString(s, -1); len(links) > 0 {
		var firstErr error
		for _, link := range links {
			inv, err := parseLink(link)
			if err == nil || errors.Is(err, ErrTooNew) {
				if err == nil && firstErr != nil {
					inv.Warning = joinWarnings(fmt.Sprintf("ignored a broken link (%v)", firstErr), inv.Warning)
				}
				return inv, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		// Every potato://join/ token was broken; a valid address (possibly
		// with a lost or capitalised prefix and options) may still be
		// elsewhere in the message.
		if addr, ferr := findAddr(s); ferr == nil {
			warn := fmt.Sprintf("ignored a broken link (%v)", firstErr)
			if q := queryAfter(s, addr); q != "" {
				inv, err := parseLink(prefix + string(addr) + q)
				if err != nil {
					return Invite{}, err
				}
				inv.Warning = joinWarnings(warn, inv.Warning)
				return inv, nil
			}
			return Invite{Addr: addr, Warning: warn}, nil
		}
		return Invite{}, firstErr
	}
	addr, err := findAddr(s)
	if err != nil {
		return Invite{}, err
	}
	// A link that lost or changed its potato://join/ prefix (copied from
	// "tc" onward, say) still carries its options; read them, so an app
	// tag isn't lost along with the prefix.
	if q := queryAfter(s, addr); q != "" {
		return parseLink(prefix + string(addr) + q)
	}
	return Invite{Addr: addr}, nil
}

// queryAfter returns the "?..." options that directly follow addr in s,
// up to whitespace or closing punctuation, or "".
func queryAfter(s string, addr tailcat.Addr) string {
	i := strings.Index(s, string(addr))
	if i < 0 {
		return ""
	}
	rest := s[i+len(addr):]
	if !strings.HasPrefix(rest, "?") {
		return ""
	}
	if j := strings.IndexAny(rest, " \t\r\n<>\"'`"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// trimJunk drops trailing characters that can't be part of a port list or
// version number, such as "?", "--" or "…" stuck to a link in a message.
func trimJunk(v string) string {
	return strings.TrimRightFunc(v, func(r rune) bool {
		return (r < '0' || r > '9') && r != ','
	})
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
	// HTML and some mail clients escape "&" in links.
	query = strings.ReplaceAll(query, "&amp;", "&")
	// Note an app tag before anything else can fail, so a damaged tagged
	// invite is never mistaken for an untagged one.
	inv.Tagged = strings.HasPrefix(query, "app=") || strings.Contains(query, "&app=")
	q, err := url.ParseQuery(query)
	if err != nil {
		inv.Warning = fmt.Sprintf("ignored unreadable invite options (%v)", err)
		return inv, nil
	}
	if inv.Tagged {
		raw := strings.TrimRight(q.Get("app"), ".,;:!?)]}")
		if appRE.MatchString(raw) {
			inv.App = raw
		} else {
			inv.Warning = "ignored an invalid app name"
		}
	}
	if raw := q.Get("v"); raw != "" {
		n, err := strconv.Atoi(trimJunk(raw))
		if err != nil || n < 1 {
			inv.Warning = fmt.Sprintf("ignored invalid invite version %q", q.Get("v"))
			return inv, nil
		}
		if n > Version {
			return Invite{}, fmt.Errorf("%w (invite v%d, this build reads up to v%d)", ErrTooNew, n, Version)
		}
		inv.Version = n
	}
	if inv.Version >= 1 && (!q.Has("tcp") || !q.Has("udp") || bareKey(query, "tcp") || bareKey(query, "udp")) {
		// Every v1 invite names both lists, each with "=" (an empty list
		// is "udp="); this one was cut short.
		inv.Warning = joinWarnings(inv.Warning, "the invite's port list is missing or incomplete (it may have been cut short)")
		return inv, nil
	}
	if q.Has("tcp") || q.Has("udp") {
		tcp, terr := ParsePorts(trimJunk(q.Get("tcp")))
		udp, uerr := ParsePorts(trimJunk(q.Get("udp")))
		if err := cmp.Or(terr, uerr); err != nil {
			inv.Warning = joinWarnings(inv.Warning, fmt.Sprintf("ignored the invite's ports (%v)", err))
			return inv, nil
		}
		inv.TCP, inv.UDP, inv.HasPorts = tcp, udp, true
		if raw := q.Get("backend"); raw != "" {
			n, err := strconv.ParseUint(trimJunk(raw), 10, 16)
			if err != nil || !slices.Contains(tcp, uint16(n)) {
				// Not fatal: the first TCP port is the fallback.
				inv.Warning = joinWarnings(inv.Warning, fmt.Sprintf("ignored backend port %q: not one of the shared TCP ports", raw))
			} else {
				inv.Backend = uint16(n)
			}
		}
	}
	return inv, nil
}

func joinWarnings(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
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

// bareKey says whether query names key without "=", as a link cut
// right after the key does.
func bareKey(query, key string) bool {
	for _, part := range strings.Split(query, "&") {
		if part == key {
			return true
		}
	}
	return false
}
