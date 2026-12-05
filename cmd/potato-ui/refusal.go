package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// codeLaunchFailed is potato's code for a game it couldn't start; the
// join then stops.
const codeLaunchFailed = "launch-failed"

// JoinRefusal is why potato refused to join, as the Join screen shows it:
// what happened and what to do. Like HostRefusal, it always carries the
// CLI's own message.
type JoinRefusal struct {
	Code    string `json:"code"`
	Title   string `json:"title"`
	Message string `json:"message"`
	Advice  string `json:"advice,omitempty"`
	// Retry offers to join the same invite again: the problem is on this
	// PC or its network, and may be gone by then.
	Retry bool `json:"retry,omitempty"`
}

// describeJoinRefusal turns the stopped error of a join that never
// started forwarding into what the Join screen shows. It is nil for an
// error without a code, which the status line shows as it is. plan is
// the invite's, for naming its app.
func describeJoinRefusal(e *stream.Error, plan joinplan.Plan) *JoinRefusal {
	if e == nil || e.Code == "" {
		return nil
	}
	r := &JoinRefusal{Code: e.Code, Title: "potato couldn't join", Message: e.Message}
	// The port might be a game's or a server's (a UDP port is often a
	// game's own), so name both.
	local := "a local server or game"
	if plan.Profile != nil {
		local += " for " + plan.Profile.Name
	}
	// port names the port a port refusal is about, if its details say.
	port, proto := "One of the invite's ports", "tcp"
	var lp stream.LocalPort
	if json.Unmarshal(e.Details, &lp) == nil && lp.Port != 0 && (lp.Proto == "tcp" || lp.Proto == "udp") {
		port, proto = fmt.Sprintf("%s port %d", strings.ToUpper(lp.Proto), lp.Port), lp.Proto
		if lp.Bind != "" {
			port += " on " + lp.Bind
		}
	}
	switch e.Code {
	case "port-busy":
		r.Title, r.Retry = "A port this invite needs is in use", true
		r.Advice = fmt.Sprintf("%s is already taken by another program on this PC: perhaps %s, or another potato join. Close it, then try again. If the server runs on this PC, you don't need to join: point your app at it directly.", port, local)
	case "port-unavailable":
		r.Title, r.Retry = "Windows won't let potato open a port", true
		r.Advice = fmt.Sprintf("%s can't be opened. Another program may hold it for itself, Windows may have reserved it (Hyper-V, WSL and Docker reserve port ranges; `netsh int ipv4 show excludedportrange protocol=%s` lists them), or security software blocks it.", port, proto)
	case "connect-failed":
		r.Title, r.Retry = "potato couldn't reach its network", true
		r.Advice = "Check this PC's internet connection, and that a firewall or VPN isn't blocking potato.exe, then try again. A host that is offline doesn't cause this: potato would wait for them."
	case codeLaunchFailed:
		game := "the game"
		if plan.Profile != nil {
			game = plan.Profile.Name
		}
		r.Title, r.Retry = "potato couldn't start "+game, true
		r.Advice = "The join stopped and freed its ports. Try again joins again; once it forwards, press Launch, or Change program… to pick another program for " + game + "."
	case "invite-invalid":
		// This window checked the invite before starting potato, so
		// potato.exe reads invites differently: most likely it is older
		// (an invite from a newer potato, say).
		r.Title = "potato.exe can't read this invite"
		r.Advice = "This window reads it, so potato.exe is probably older than this window. Install both from the same release, then join again. If they already match, ask the host to send the invite again."
	}
	return r
}

// HostRefusal is why potato refused to start hosting, as the window shows
// it: what happened, what it advises, and what it offers to do. The CLI's
// own message is always shown, so a code this window doesn't know still
// says what to do.
type HostRefusal struct {
	Code    string `json:"code"`
	Title   string `json:"title"`
	Message string `json:"message"`
	Advice  string `json:"advice,omitempty"`
	// Audience, for an audience change, says exactly which service would
	// become reachable and by whom. The window then offers Keep access
	// and start, which confirms this change and nothing else.
	Audience *AudienceView `json:"audience,omitempty"`
	// StartShare, when set, offers to start that saved share instead.
	StartShare string `json:"startShare,omitempty"`
	// SeparateApp, when set, offers to share that app as a new saved
	// share instead: its own invite and guest list, so nobody who has
	// access now reaches it.
	SeparateApp string `json:"separateApp,omitempty"`
	// Choose offers to choose what to share: an app or ports, as a new
	// saved share.
	Choose bool `json:"choose,omitempty"`
	// Rename says a new share's name was taken: the window shows the new
	// share form again, with what was typed, to pick another.
	Rename bool `json:"rename,omitempty"`
}

// nameTaken says potato refused to create a share because it exists:
// recorded (share-exists), or running in another potato (share-busy).
func nameTaken(e *stream.Error) bool {
	return e != nil && (e.Code == "share-exists" || e.Code == "share-busy")
}

// describeNameTaken is the refusal of a create run whose name, share,
// was taken since the window listed the shares.
func describeNameTaken(e *stream.Error, share string) *HostRefusal {
	r := &HostRefusal{Code: e.Code, Title: fmt.Sprintf("Share %q already exists", share), Message: e.Message, Rename: true}
	r.Advice = "Nothing was started or changed. Choose another name, or pick the existing share in the Shares list."
	if e.Code == "share-busy" {
		r.Advice = "Another potato is hosting it. Nothing was started or changed. Choose another name, or pick the existing share in the Shares list once that potato stops."
	}
	return r
}

// AudienceView is an audience-change refusal's details, for people.
type AudienceView struct {
	// Share names the identity: a saved share, or the default one.
	Share string `json:"share"`
	// Recorded is what it shared before ("unknown" without a record), and
	// Requested what this start would share.
	Recorded  string `json:"recorded"`
	Requested string `json:"requested"`
	// Who says who would reach the new service, and Friends lists the
	// approved friends who keep access.
	Who     string   `json:"who"`
	Friends []string `json:"friends"`
	// Blocked counts friends who stay blocked.
	Blocked int `json:"blocked"`
}

// inviteHoldersNote is what an open share's audience change means: open
// mode admits whoever holds the invite, so nobody is listed.
const inviteHoldersNote = "Anyone with the existing invite can connect to the new destination unless you have blocked them."

// describeRefusal turns the stopped error of a host run that never went
// online into what the window shows. keep is the -keep-guests digest that confirms an audience change,
// "" for any other refusal (or one whose details can't be read: the
// window then shows the message and offers nothing it can't bind to).
func describeRefusal(e *stream.Error) (r *HostRefusal, keep string) {
	r = &HostRefusal{Code: e.Code, Title: "potato refused to start", Message: e.Message}
	switch e.Code {
	case "audience-change":
		r.Title = "Starting would change what friends can reach"
		var d stream.AudienceChange
		if json.Unmarshal(e.Details, &d) != nil || d.Digest == "" {
			return r, ""
		}
		r.Audience = describeAudience(d)
		r.Advice = "Keep access and start lets them reach the new service. Cancel changes nothing."
		if _, ok := apps.Lookup(d.Requested.App); ok {
			r.SeparateApp = d.Requested.App
			r.Advice = "Keep access and start lets them reach the new service. Create a separate share gives it its own invite and guest list instead. Cancel changes nothing."
		}
		return r, d.Digest
	case "identity-adopted":
		r.Title = "Your invite moved to a saved share"
		var d stream.IdentityAdopted
		if json.Unmarshal(e.Details, &d) != nil || d.Share == "" {
			return r, ""
		}
		if d.Removed {
			r.Advice = fmt.Sprintf("Share %q, and its invite, was removed since. Create a new share in the Shares panel, with its own invite.", d.Share)
			return r, ""
		}
		r.StartShare = d.Share
		r.Advice = fmt.Sprintf("Start share %q to keep your invite and approved friends.", d.Share)
	case "adopt-pending":
		r.Title = "Moving your invite into a saved share is unfinished"
		r.Advice = "Nothing was started. Finish or undo the move in a terminal, as the message says, then start again."
	case "no-service":
		r.Title, r.Choose = "Choose what to share", true
		r.Advice = "This identity has never shared anything, and potato serves any app, so it doesn't guess. Create a share for an app from the catalog or for your server's own ports."
	case "identity-missing":
		r.Title = "Your host identity is missing, but its backup isn't"
		r.Advice = "Nothing was started or replaced. In a terminal, run the -restore command in the message to keep your invite and friends, or -new to start over (old invites stop working)."
	case "share-busy":
		r.Title = "Already hosting outside this window"
		r.Advice = "Another potato is hosting this share. Stop it there, then start again here."
	case "record-invalid", "record-too-new":
		r.Title = "The share's record can't be read"
		r.Advice = "Nothing was changed. The message names the file: fix or remove it, or use the potato that wrote it."
	}
	return r, ""
}

func describeAudience(d stream.AudienceChange) *AudienceView {
	v := &AudienceView{
		Share:     "the default identity",
		Recorded:  "unknown: nothing was recorded before",
		Requested: describeService(d.Requested),
		Friends:   []string{},
		Blocked:   len(d.Blocked),
	}
	if d.Share != "" {
		v.Share = fmt.Sprintf("share %q", d.Share)
	}
	if d.Recorded != nil {
		v.Recorded = describeService(*d.Recorded)
	}
	// Open mode admits whoever holds the invite, so a list of approved
	// friends would understate who keeps access: list them only in
	// approval mode.
	switch {
	case d.InviteHolders:
		v.Who = inviteHoldersNote
	case len(d.Approved) == 0:
		v.Who = "No approved friends yet, but the new service would be shared with whoever you approve."
	default:
		v.Who = "These approved friends keep access:"
		v.Friends = append(v.Friends, d.Approved...)
	}
	return v
}

// describeService says what a share serves: "fika at 127.0.0.1 · TCP 6969 ·
// UDP 25565".
func describeService(s stream.Service) string {
	if ports := describePorts(s.Ports); ports != "" {
		return s.App + " at " + s.Target + " · " + ports
	}
	return s.App + " at " + s.Target
}

// describePorts says which ports: "TCP 6969 · UDP 25565".
func describePorts(eps []stream.Endpoint) string {
	var tcp, udp []string
	for _, p := range eps {
		switch p.Proto {
		case "tcp":
			tcp = append(tcp, fmt.Sprint(p.Port))
		case "udp":
			udp = append(udp, fmt.Sprint(p.Port))
		}
	}
	var parts []string
	if len(tcp) > 0 {
		parts = append(parts, "TCP "+strings.Join(tcp, ", "))
	}
	if len(udp) > 0 {
		parts = append(parts, "UDP "+strings.Join(udp, ", "))
	}
	return strings.Join(parts, " · ")
}
