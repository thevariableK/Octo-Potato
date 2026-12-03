package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/access"
)

// audienceDetails is what an audience-change refusal asks the host to
// confirm: which share, the service it recorded and the one this start
// asks for, the access mode, and every saved access decision. Its digest
// is what -keep-guests=<digest> confirms, so a confirmation applies only
// to the exact change and audience it was shown with. Removing a block
// changes the digest too: in open mode that widens who can use the
// existing invite while the approvals and mode stay the same.
type audienceDetails struct {
	// Share is the share's name; "" is the default identity.
	Share string `json:"share"`
	// KeyFile is the share's identity.
	KeyFile string `json:"keyFile"`
	// Recorded is what the share last shared; null when nothing was
	// recorded (an unknown baseline).
	Recorded *shareRecordInfo `json:"recorded"`
	// Requested is what this start would share.
	Requested shareRecordInfo `json:"requested"`
	// Open is the requested access mode (-open). InviteHolders is whether
	// anyone holding the current invite gets in: open mode on an identity
	// that already has an invite.
	Open          bool `json:"open"`
	InviteHolders bool `json:"inviteHolders"`
	// Approved and Blocked are the saved decisions, as friend IDs, sorted.
	Approved []string `json:"approved"`
	Blocked  []string `json:"blocked"`

	// The digest also covers what the fields above only abbreviate: the
	// identity in KeyFile, and the friends' full keys (an ID is a prefix).
	identity                  string
	approvedKeys, blockedKeys []string
}

func recordInfo(r serviceRecord) shareRecordInfo {
	return shareRecordInfo{App: r.App, Target: r.Target.String(), Ports: r.Ports, Primary: r.Primary}
}

func newAudienceDetails(share, keyFile string, prev serviceRecord, havePrev bool, next serviceRecord, open, inviteHolders bool, st *access.Store) audienceDetails {
	d := audienceDetails{
		Share: share, KeyFile: keyFile, Requested: recordInfo(next),
		Open: open, InviteHolders: inviteHolders,
		Approved: []string{}, Blocked: []string{},
	}
	if havePrev {
		r := recordInfo(prev)
		d.Recorded = &r
	}
	for _, e := range st.List() {
		switch {
		case e.Status == access.Allowed && !e.Transient:
			d.Approved = append(d.Approved, access.ID(e.Key))
			d.approvedKeys = append(d.approvedKeys, e.Key.String())
		case e.Status == access.Blocked:
			d.Blocked = append(d.Blocked, access.ID(e.Key))
			d.blockedKeys = append(d.blockedKeys, e.Key.String())
		}
	}
	for _, l := range [][]string{d.Approved, d.Blocked, d.approvedKeys, d.blockedKeys} {
		slices.Sort(l)
	}
	d.identity = identityAt(keyFile)
	return d
}

// identityAt is the public key of the identity a start at keyFile would
// use, as far as can be told without loading it: the primary's, else the
// backup's, else "" (a new identity).
func identityAt(keyFile string) string {
	for _, p := range []string{keyFile, backupPath(keyFile)} {
		if b, err := os.ReadFile(p); err == nil {
			if k, err := decodeKeys(b); err == nil {
				return k.Node.Public().String()
			}
		}
	}
	return ""
}

// digestLen is the length of a -keep-guests digest, in hex digits.
const digestLen = 16

// digest identifies d: the first 8 bytes of the SHA-256 of its JSON, in
// hex. It guards against a confirmation being applied to a different
// change by mistake, not against someone forging one: whoever can run
// potato as the host can pass a bare -keep-guests anyway.
func (d audienceDetails) digest() string {
	b, err := json.Marshal(struct {
		Details                   audienceDetails
		Identity                  string
		ApprovedKeys, BlockedKeys []string
	}{d, d.identity, d.approvedKeys, d.blockedKeys})
	if err != nil {
		panic(err) // plain data: can't fail
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:digestLen/2])
}

// keepFlag is -keep-guests: bare, it is a boolean; -keep-guests=<digest>
// confirms one refusal's change.
type keepFlag struct {
	keep   bool
	digest string
}

func (k *keepFlag) String() string {
	switch {
	case k == nil || !k.keep:
		return "false"
	case k.digest != "":
		return k.digest
	}
	return "true"
}

func (k *keepFlag) Set(v string) error {
	if b, err := strconv.ParseBool(v); err == nil {
		*k = keepFlag{keep: b}
		return nil
	}
	v = strings.ToLower(v)
	if !validDigest(v) {
		return errors.New("give the digest from the refusal (16 hex digits), or no value")
	}
	*k = keepFlag{keep: true, digest: v}
	return nil
}

// IsBoolFlag lets -keep-guests stand alone.
func (k *keepFlag) IsBoolFlag() bool { return true }

func validDigest(s string) bool {
	if len(s) != digestLen {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
