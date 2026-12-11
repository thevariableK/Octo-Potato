package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/netip"
	"strings"
	"text/tabwriter"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/joinplan"
	"github.com/thevariableK/Octo-Potato/internal/lists"
)

// listSchema versions the JSON that `potato apps -json` and `potato
// shares -json` print (see lists.Schema).
const listSchema = lists.Schema

// appsList is `potato apps -json`: the catalog, for programs such as the
// companion. Profiles appear as in the catalog files. "custom" is not a
// profile: it means ports the host gives by hand.
type appsList struct {
	Schema int `json:"schema"`
	// Catalog is the catalog's revision (apps.Revision).
	Catalog string         `json:"catalog"`
	Apps    []apps.Profile `json:"apps"`
}

// writeJSON prints v as indented JSON.
func writeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// runAppsCmd lists the application catalog.
func runAppsCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("apps", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the catalog as JSON, for programs")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("apps: unexpected argument %q", fs.Arg(0))
	}
	if err := apps.Err(); err != nil {
		return fmt.Errorf("this potato's app catalog is broken: %w", err)
	}
	if *asJSON {
		return writeJSON(out, appsList{Schema: listSchema, Catalog: apps.Revision(), Apps: append([]apps.Profile{}, apps.All()...)})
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

// offer runs the plan's action once the ports are forwarding. sptSpec is
// join's -spt value and sptSet whether it was given.
// What the friend should do is written to out. wait, if non-nil, is
// closed when a background launcher edit has finished (see setupLauncher).
func offer(ctx context.Context, out io.Writer, ev *events, p joinplan.Plan, show netip.Addr, sptSpec string, sptSet bool) (wait <-chan struct{}) {
	explicitSPT := sptSet && sptSpec != "off" && sptSpec != "auto"
	switch {
	case p.IsSelfTest():
		addr := netip.AddrPortFrom(show, p.Primary)
		fmt.Fprintf(out, "Connection test ready. Open http://%s/ in your browser, or run with -test (or press Run connection test in the window).\n", addr)
		if explicitSPT {
			log.Printf("-spt ignored: this invite is for a connection test, not SPT")
		}
		return nil
	case p.Profile != nil:
		addr := netip.AddrPortFrom(show, p.Primary)
		switch p.Profile.Action.Kind {
		case apps.ActionSPT:
			_, wait = setupLauncher(ctx, out, ev, sptSpec, hostID(p.Invite.Addr), addr)
			return wait
		case apps.ActionOpenURL:
			fmt.Fprintf(out, "Open %s in your browser. %s\n", p.Profile.URL(addr), p.Profile.Friend)
		case apps.ActionCopyAddress:
			fmt.Fprintf(out, "Address: %s\n%s\n", addr, p.Profile.Friend)
		}
		if explicitSPT {
			log.Printf("-spt ignored: this invite is for %s, not SPT", p.Profile.Name)
		}
	case p.Invite.Tagged:
		// Custom ports, an unknown app, or ports that no longer fit it:
		// plain addresses, and the SPT launcher only if asked for.
		fmt.Fprintln(out, "Point your app at:")
		for _, pp := range []struct {
			proto string
			ports []uint16
		}{{"TCP", p.TCP}, {"UDP", p.UDP}} {
			for _, port := range pp.ports {
				fmt.Fprintf(out, "  %s %s\n", pp.proto, netip.AddrPortFrom(show, port))
			}
		}
		if explicitSPT && len(p.TCP) > 0 {
			_, wait = setupLauncher(ctx, out, ev, sptSpec, hostID(p.Invite.Addr), netip.AddrPortFrom(show, p.Invite.BackendPort(p.TCP)))
		}
	case len(p.TCP) > 0:
		// An untagged invite from an older host: as before.
		_, wait = setupLauncher(ctx, out, ev, sptSpec, hostID(p.Invite.Addr), netip.AddrPortFrom(show, p.Invite.BackendPort(p.TCP)))
	}
	return wait
}
