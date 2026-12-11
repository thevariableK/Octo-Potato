// Package joinplan resolves what joining an invite will do: which local
// ports open, which app the invite is for, and what the friend gets once
// the ports work. `potato link` and the companion show it before asking,
// and `potato join` carries it out, so the three can't disagree.
package joinplan

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"

	"github.com/tailscale/tailcat"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
)

// Plan is a resolved invite.
type Plan struct {
	Invite   invite.Invite
	TCP, UDP []uint16
	// Profile is set when the invite names an app this potato knows and
	// the ports still fit it; Primary is then its main port.
	Profile *apps.Profile
	Primary uint16
	// Note says why a tagged invite only gets plain addresses.
	Note string
}

// IsSelfTest reports whether the resolved plan is for potato's built-in
// connection test with one TCP port and one UDP port.
func (p Plan) IsSelfTest() bool {
	return p.Invite.App == apps.SelfTest && len(p.TCP) == 1 && len(p.UDP) == 1
}

// ErrDamaged is a tagged invite whose ports were lost.
var ErrDamaged = errors.New("damaged invite")

// ErrNoPorts is a join that would forward nothing.
var ErrNoPorts = errors.New("nothing to forward")

// Resolve plans joining inv. tcpFlag and udpFlag are join's port flags,
// and set holds the flags given on the command line (nil for none). Pass
// invite.DefaultTCP and invite.DefaultUDP when there are no flags.
func Resolve(inv invite.Invite, tcpFlag, udpFlag string, set map[string]bool) (Plan, error) {
	p := Plan{Invite: inv}
	var err error
	if inv.Tagged && !inv.HasPorts {
		// A new invite lost its ports. Falling back to the old defaults
		// would point the friend at the wrong app; only explicit flags do.
		if !set["tcp"] && !set["udp"] {
			what := "this invite"
			if inv.App != "" {
				what = "this " + AppName(inv.App) + " invite"
			}
			why := ""
			if inv.Warning != "" {
				why = " (" + inv.Warning + ")"
			}
			// The CLI adds that -tcp and -udp also work; a clicked link
			// or the companion can't take them.
			return p, fmt.Errorf("%w: %s lost its port list on the way%s. Ask the host for a fresh invite",
				ErrDamaged, what, why)
		}
		if p.TCP, err = portsIf(set["tcp"], tcpFlag); err != nil {
			return p, err
		}
		if p.UDP, err = portsIf(set["udp"], udpFlag); err != nil {
			return p, err
		}
	} else {
		if p.TCP, err = PortsFor(tcpFlag, set["tcp"], inv.TCP, inv.HasPorts); err != nil {
			return p, err
		}
		if p.UDP, err = PortsFor(udpFlag, set["udp"], inv.UDP, inv.HasPorts); err != nil {
			return p, err
		}
	}
	if len(p.TCP) == 0 && len(p.UDP) == 0 {
		if set["tcp"] || set["udp"] {
			return p, fmt.Errorf("%w: no TCP or UDP ports from the invite or flags", ErrNoPorts)
		}
		return p, fmt.Errorf("%w: this invite shares no ports. Ask the host for a fresh invite", ErrNoPorts)
	}
	if inv.App == "" || inv.App == apps.Custom {
		return p, nil
	}
	if inv.App == apps.SelfTest {
		if len(p.TCP) != 1 || len(p.UDP) != 1 {
			p.Note = "these ports don't match a connection test's, so potato shows plain addresses"
			return p, nil
		}
		p.Primary = p.TCP[0]
		return p, nil
	}
	prof, ok := apps.Lookup(inv.App)
	if !ok {
		p.Note = fmt.Sprintf("this potato doesn't know the app %q (a newer one may); showing plain addresses", inv.App)
		return p, nil
	}
	port, ok := prof.PrimaryIn(p.TCP, p.UDP)
	if !ok {
		p.Note = fmt.Sprintf("these ports don't match %s's, so potato shows plain addresses", prof.Name)
		return p, nil
	}
	p.Profile, p.Primary = &prof, port
	return p, nil
}

// PortsFor picks the ports to forward: the invite's, unless the user set
// the flag explicitly; the flag's value (its default) for invites without
// ports.
func PortsFor(flagVal string, explicit bool, fromInvite []uint16, hasPorts bool) ([]uint16, error) {
	if explicit || !hasPorts {
		return invite.ParsePorts(flagVal)
	}
	return fromInvite, nil
}

func portsIf(given bool, flagVal string) ([]uint16, error) {
	if !given {
		return nil, nil
	}
	return invite.ParsePorts(flagVal)
}

// HostID is the short ID of the host's key in an invite. The host's banner
// prints the same ID, so a friend can check an invite is really from the
// host they expect.
func HostID(addr tailcat.Addr) string {
	ci, err := tailcat.ParseAddr(addr)
	if err != nil {
		return "?"
	}
	return access.ID(ci.ServerPublic.NodePublic)
}

// AppName is how an app ID is shown: its catalog name if known. Invites
// only ever yield well-formed IDs, so an unknown one is safe to print.
func AppName(id string) string {
	if p, ok := apps.Lookup(id); ok {
		return p.Name
	}
	return id
}

// AppLabel describes the invite's app; "" for an untagged invite, which
// keeps the old presentation.
func (p Plan) AppLabel() string {
	switch {
	case p.Profile != nil:
		return p.Profile.Name
	case p.Invite.App == apps.Custom:
		return "custom ports"
	case p.Invite.App == apps.SelfTest:
		return "Connection test"
	case p.Invite.App != "":
		return p.Invite.App
	case p.Invite.Tagged:
		return "(the invite's app name was unreadable)"
	}
	return ""
}

// Then says what potato does once connected; "" for an untagged invite.
func (p Plan) Then(bind netip.Addr) string {
	if p.IsSelfTest() {
		return fmt.Sprintf("run the built-in TCP/UDP check, or open http://%s/ in your browser", netip.AddrPortFrom(bind, p.Primary))
	}
	if p.Profile == nil {
		if p.Invite.Tagged {
			return "potato prints the addresses to point your app at"
		}
		return ""
	}
	addr := netip.AddrPortFrom(bind, p.Primary)
	switch p.Profile.Action.Kind {
	case apps.ActionSPT:
		return fmt.Sprintf("add the host to your SPT launcher at %s (potato does it if it finds SPT next to potato.exe)", addr)
	case apps.ActionOpenURL:
		return "open " + p.Profile.URL(addr) + " in your browser"
	case apps.ActionCopyAddress:
		return fmt.Sprintf("connect %s to %s", p.Profile.Name, addr)
	}
	return ""
}

// Notes are the invite's warning and the plan's note, if any.
func (p Plan) Notes() []string {
	var n []string
	for _, s := range []string{p.Invite.Warning, p.Note} {
		if s != "" {
			n = append(n, s)
		}
	}
	return n
}

// Preview writes the lines `potato link` shows before asking to join.
func (p Plan) Preview(out io.Writer, bind netip.Addr) {
	fmt.Fprintf(out, "  host ID: %s\n", HostID(p.Invite.Addr))
	if l := p.AppLabel(); l != "" {
		fmt.Fprintf(out, "  app:     %s\n", l)
	}
	fmt.Fprintf(out, "  ports:   TCP %s, UDP %s on %s\n", PortList(p.TCP), PortList(p.UDP), bind)
	if t := p.Then(bind); t != "" {
		fmt.Fprintf(out, "  then:    %s\n", t)
	}
	for _, n := range p.Notes() {
		fmt.Fprintf(out, "  note:    %s\n", n)
	}
}

// PortList shows ports as "6969,8080", or "none".
func PortList(ports []uint16) string {
	if len(ports) == 0 {
		return "none"
	}
	s := make([]string, len(ports))
	for i, x := range ports {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

// Access is what the friend uses once the ports forward: a heading, the
// text to copy, and directions.
type Access struct {
	Label string
	Text  string
	Help  string
}

// Access describes the friend's way in once the ports forward on bind. It
// is empty when nothing is forwarded.
func (p Plan) Access(bind netip.Addr) Access {
	if p.IsSelfTest() {
		return Access{
			Label: "Test page (browser)",
			Text:  fmt.Sprintf("http://%s/", netip.AddrPortFrom(bind, p.Primary)),
			Help:  "Open in any browser to verify HTTP forwarding, or run the automated TCP + UDP check below.",
		}
	}
	if p.Profile != nil {
		addr := netip.AddrPortFrom(bind, p.Primary)
		switch p.Profile.Action.Kind {
		case apps.ActionSPT:
			// potato only adds the server when it finds SPT, and the
			// profile's directions assume it did.
			return Access{Label: "SPT launcher address", Text: addr.String(),
				Help: "If the log doesn't say potato added this server to your SPT launcher, add it there yourself. " + p.Profile.Friend}
		case apps.ActionOpenURL:
			return Access{Label: "Browser address", Text: p.Profile.URL(addr), Help: "Open it in your browser. " + p.Profile.Friend}
		case apps.ActionCopyAddress:
			return Access{Label: p.Profile.Name + " address", Text: addr.String(), Help: p.Profile.Friend}
		}
	}
	if !p.Invite.Tagged && len(p.TCP) > 0 {
		// An untagged invite from an older host: its backend goes in the
		// SPT launcher, as before.
		return Access{Label: "Launcher address", Text: netip.AddrPortFrom(bind, p.Invite.BackendPort(p.TCP)).String()}
	}
	var labeled []string
	var last Access
	for _, pp := range []struct {
		proto string
		ports []uint16
	}{{"TCP", p.TCP}, {"UDP", p.UDP}} {
		for _, port := range pp.ports {
			addr := netip.AddrPortFrom(bind, port).String()
			labeled = append(labeled, pp.proto+" "+addr)
			last = Access{Label: pp.proto + " address", Text: addr, Help: "Point your app at it."}
		}
	}
	switch len(labeled) {
	case 0:
		return Access{}
	case 1:
		// One address: copy it bare, so it pastes into the app as is.
		return last
	}
	return Access{Label: "Addresses", Text: strings.Join(labeled, ", "), Help: "Point your app at the one it needs."}
}
