// Package invite encodes and decodes the join links friends send each other.
//
// An invite is a tailcat address wrapped in a potato:// URI so it can be
// registered as a one-click link handler:
//
//	potato://join/tcAAEC...
//
// Parse is deliberately forgiving: people paste invites out of chat messages,
// so it accepts the bare tailcat address, the URI, or either one buried in
// surrounding text.
package invite

import (
	"errors"
	"regexp"
	"strings"

	"github.com/tailscale/tailcat"
)

// Scheme is the URI scheme used for invite links.
const Scheme = "potato"

const prefix = Scheme + "://join/"

// tcToken matches a tailcat address: "tc" followed by unpadded base64url.
var tcToken = regexp.MustCompile(`\btc[A-Za-z0-9_-]{16,}`)

// Format returns the invite link for a tailcat address.
func Format(addr tailcat.Addr) string {
	return prefix + string(addr)
}

// ErrNoInvite is returned when the input contains no tailcat address.
var ErrNoInvite = errors.New("no invite found: expected potato://join/tc... or a tc... address")

// Parse extracts and validates a tailcat address from s.
func Parse(s string) (tailcat.Addr, error) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, prefix); i >= 0 {
		s = s[i+len(prefix):]
	}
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
