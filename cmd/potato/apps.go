package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/netip"
	"strings"
	"text/tabwriter"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/invite"
)

// runAppsCmd lists the application catalog.
func runAppsCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("apps", flag.ExitOnError)
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("apps: unexpected argument %q", fs.Arg(0))
	}
	if err := apps.Err(); err != nil {
		return fmt.Errorf("this potato's app catalog is broken: %w", err)
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAPP\tSHARES\tFRIENDS GET\tSTATUS")
	for _, p := range apps.All() {
		eps := make([]string, len(p.Endpoints))
		for i, e := range p.Endpoints {
			eps[i] = e.String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, strings.Join(eps, ", "), actionLabel(p.Action.Kind), p.Status)
	}
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", apps.Custom, "(anything else)", "the -tcp/-udp ports you give", "the addresses", "-")
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "\n`potato host -app <id>` shares one, as its own share with its own invite and guest list.")
	fmt.Fprintln(out, "Candidates haven't passed a field test across two networks yet.")
	return nil
}

func actionLabel(kind string) string {
	switch kind {
	case apps.ActionSPT:
		return "SPT launcher entry"
	case apps.ActionOpenURL:
		return "a browser address"
	case apps.ActionCopyAddress:
		return "an address to enter"
	}
	return kind
}

// joinPlan is what joining an invite will do: which local ports it opens
// and what it offers once they work. `potato link` shows it before asking,
// and `potato join` carries it out, so the two can't disagree.
type joinPlan struct {
	inv      invite.Invite
	tcp, udp []uint16
	// profile is set when the invite names an app this potato knows and
	// the ports still fit it; primary is then its main port.
	profile *apps.Profile
	primary uint16
	// note says why a tagged invite only gets plain addresses.
	note string
}

// errDamagedTagged is a tagged invite whose ports were lost.
var errDamagedTagged = errors.New("damaged invite")

// planJoin resolves an invite and join's port flags. set holds the flags
// given on the command line.
func planJoin(inv invite.Invite, tcpFlag, udpFlag string, set map[string]bool) (joinPlan, error) {
	p := joinPlan{inv: inv}
	var err error
	if inv.Tagged && !inv.HasPorts {
		// A new invite lost its ports. Falling back to the old defaults
		// would point the friend at the wrong app; only explicit flags do.
		if !set["tcp"] && !set["udp"] {
			what := "this invite"
			if inv.App != "" {
				what = "this " + appName(inv.App) + " invite"
			}
			why := ""
			if inv.Warning != "" {
				why = " (" + inv.Warning + ")"
			}
			return p, fmt.Errorf("%w: %s lost its port list on the way%s. Ask the host for a fresh invite, or give the ports with -tcp and -udp",
				errDamagedTagged, what, why)
		}
		if p.tcp, err = portsIf(set["tcp"], tcpFlag); err != nil {
			return p, err
		}
		if p.udp, err = portsIf(set["udp"], udpFlag); err != nil {
			return p, err
		}
	} else {
		if p.tcp, err = joinPortsFor(tcpFlag, set["tcp"], inv.TCP, inv.HasPorts); err != nil {
			return p, err
		}
		if p.udp, err = joinPortsFor(udpFlag, set["udp"], inv.UDP, inv.HasPorts); err != nil {
			return p, err
		}
	}
	if inv.App == "" || inv.App == apps.Custom {
		return p, nil
	}
	prof, ok := apps.Lookup(inv.App)
	if !ok {
		p.note = fmt.Sprintf("this potato doesn't know the app %q (a newer one may); showing plain addresses", inv.App)
		return p, nil
	}
	port, ok := prof.PrimaryIn(p.tcp, p.udp)
	if !ok {
		p.note = fmt.Sprintf("these ports don't match %s's, so potato shows plain addresses", prof.Name)
		return p, nil
	}
	p.profile, p.primary = &prof, port
	return p, nil
}

func portsIf(given bool, flagVal string) ([]uint16, error) {
	if !given {
		return nil, nil
	}
	return invite.ParsePorts(flagVal)
}

// appName is how an app ID is shown: its catalog name if known. Invites
// only ever yield well-formed IDs, so an unknown one is safe to print.
func appName(id string) string {
	if p, ok := apps.Lookup(id); ok {
		return p.Name
	}
	return id
}

// appLabel describes the invite's app for the preview; "" for an untagged
// invite, which keeps the old presentation.
func (p joinPlan) appLabel() string {
	switch {
	case p.profile != nil:
		return p.profile.Name
	case p.inv.App == apps.Custom:
		return "custom ports"
	case p.inv.App != "":
		return p.inv.App
	case p.inv.Tagged:
		return "(the invite's app name was unreadable)"
	}
	return ""
}

// then describes, for the preview, what potato does once connected.
func (p joinPlan) then(bind netip.Addr) string {
	if p.profile == nil {
		if p.inv.Tagged {
			return "potato prints the addresses to point your app at"
		}
		return ""
	}
	addr := netip.AddrPortFrom(bind, p.primary)
	switch p.profile.Action.Kind {
	case apps.ActionSPT:
		return fmt.Sprintf("add the host to your SPT launcher at %s (potato does it if it finds SPT next to potato.exe or in -spt)", addr)
	case apps.ActionOpenURL:
		return "open " + p.profile.URL(addr) + " in your browser"
	case apps.ActionCopyAddress:
		return fmt.Sprintf("connect %s to %s", p.profile.Name, addr)
	}
	return ""
}

// preview writes the lines `potato link` shows before asking to join.
func (p joinPlan) preview(out io.Writer, bind netip.Addr) {
	fmt.Fprintf(out, "  host ID: %s\n", hostID(p.inv.Addr))
	if l := p.appLabel(); l != "" {
		fmt.Fprintf(out, "  app:     %s\n", l)
	}
	fmt.Fprintf(out, "  ports:   TCP %s, UDP %s on %s\n", joinPorts(p.tcp), joinPorts(p.udp), bind)
	if t := p.then(bind); t != "" {
		fmt.Fprintf(out, "  then:    %s\n", t)
	}
	for _, n := range []string{p.inv.Warning, p.note} {
		if n != "" {
			fmt.Fprintf(out, "  note:    %s\n", n)
		}
	}
}

// offer runs the plan's action once the ports are forwarding. sptSpec is
// join's -spt value and sptSet whether it was given.
func (p joinPlan) offer(ctx context.Context, show netip.Addr, sptSpec string, sptSet bool) {
	explicitSPT := sptSet && sptSpec != "off" && sptSpec != "auto"
	switch {
	case p.profile != nil:
		addr := netip.AddrPortFrom(show, p.primary)
		switch p.profile.Action.Kind {
		case apps.ActionSPT:
			setupLauncher(ctx, sptSpec, hostID(p.inv.Addr), addr)
			return
		case apps.ActionOpenURL:
			fmt.Printf("Open %s in your browser. %s\n", p.profile.URL(addr), p.profile.Friend)
		case apps.ActionCopyAddress:
			fmt.Printf("Address: %s\n%s\n", addr, p.profile.Friend)
		}
		if explicitSPT {
			log.Printf("-spt ignored: this invite is for %s, not SPT", p.profile.Name)
		}
	case p.inv.Tagged:
		// Custom ports, an unknown app, or ports that no longer fit it:
		// plain addresses, and the SPT launcher only if asked for.
		fmt.Println("Point your app at:")
		for _, pp := range []struct {
			proto string
			ports []uint16
		}{{"TCP", p.tcp}, {"UDP", p.udp}} {
			for _, port := range pp.ports {
				fmt.Printf("  %s %s\n", pp.proto, netip.AddrPortFrom(show, port))
			}
		}
		if explicitSPT && len(p.tcp) > 0 {
			setupLauncher(ctx, sptSpec, hostID(p.inv.Addr), netip.AddrPortFrom(show, p.inv.BackendPort(p.tcp)))
		}
	case len(p.tcp) > 0:
		// An untagged invite from an older host: as before.
		setupLauncher(ctx, sptSpec, hostID(p.inv.Addr), netip.AddrPortFrom(show, p.inv.BackendPort(p.tcp)))
	}
}
