// Package apps is potato's catalog of application profiles: what a game or
// service shares (named endpoints, each a protocol and default port) and
// what a friend does once the tunnel is up.
//
// Profiles are reviewed data files in catalog/, embedded at build time.
// Adding a direct-connect application should need only a new file and a
// field-test result. An invite never carries a profile, only its ID, so
// nothing a host sends can add ports, executables or URLs to a friend's
// machine: the friend's own potato decides what the ID means.
package apps

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

//go:embed catalog/*.json
var catalogFS embed.FS

// Custom is the ID of a share whose ports were given by hand. It has no
// profile: friends see the concrete addresses.
const Custom = "custom"

// SelfTest is the reserved app ID for potato's built-in connection test.
const SelfTest = "selftest"

// Action kinds: what a friend's potato does once the tunnel is ready.
const (
	// ActionSPT adds the host to the SPT launcher's server list.
	ActionSPT = "spt-launcher"
	// ActionOpenURL shows an http:// URL on the primary endpoint.
	ActionOpenURL = "open-url"
	// ActionCopyAddress shows the primary endpoint's address to enter in
	// the application.
	ActionCopyAddress = "copy-address"
)

// Compatibility statuses. Only a cross-network field test makes an
// application "tested"; until then it is a "candidate".
const (
	StatusCandidate = "candidate"
	StatusTested    = "tested"
)

var (
	idRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	endpointRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

// ValidID reports whether id is well formed as an application ID. Only IDs
// that pass are ever shown to people.
func ValidID(id string) bool { return idRE.MatchString(id) }

// Endpoint is one named protocol/port pair an application listens on.
type Endpoint struct {
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Port  uint16 `json:"port"`
}

func (e Endpoint) String() string {
	return fmt.Sprintf("%s on %s %d", e.Name, strings.ToUpper(e.Proto), e.Port)
}

// Action is what a friend's potato offers once the tunnel is ready.
type Action struct {
	Kind string `json:"kind"`
	// Path is the URL path for ActionOpenURL.
	Path string `json:"path,omitempty"`
	// Launch, for ActionCopyAddress, says how potato can start the
	// application already connected to the tunnel.
	Launch *Launch `json:"launch,omitempty"`
}

// AddressArg is the launch argument potato replaces with the primary
// endpoint's local address.
const AddressArg = "{address}"

// Launch is how a friend's potato starts an application connected to the
// tunnel: the executable the friend picked themselves (never one from an
// invite or the catalog) with Args, in which AddressArg becomes the
// primary endpoint's local address. Each argument is passed as it is, not
// through a shell.
type Launch struct {
	// Executable is the program's usual file name, to help the friend
	// find it. It names nothing to run.
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// Argv is the launch arguments for the local address addr.
func (l Launch) Argv(addr netip.AddrPort) []string {
	out := make([]string, len(l.Args))
	for i, a := range l.Args {
		if a == AddressArg {
			a = addr.String()
		}
		out[i] = a
	}
	return out
}

var (
	launchFlagRE = regexp.MustCompile(`^--?[a-z][a-z0-9-]{0,31}$`)
	executableRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// validate accepts only fixed flags and the address, once: nothing in a
// launch can come from a host.
func (l Launch) validate() error {
	if !executableRE.MatchString(l.Executable) {
		return fmt.Errorf("launch: executable %q must be a plain file name", l.Executable)
	}
	if len(l.Args) == 0 || len(l.Args) > 8 {
		return errors.New("launch: give 1 to 8 arguments")
	}
	addrs := 0
	for _, a := range l.Args {
		switch {
		case a == AddressArg:
			addrs++
		case !launchFlagRE.MatchString(a):
			return fmt.Errorf("launch: argument %q must be a fixed flag or %s", a, AddressArg)
		}
	}
	if addrs != 1 {
		return fmt.Errorf("launch: the arguments must hold %s exactly once", AddressArg)
	}
	return nil
}

// Profile describes one application. Its JSON tags are the catalog file
// format and also what `potato apps -json` prints (schema 1), which the
// companion reads: renaming or removing one is a breaking change.
type Profile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Edition string `json:"edition"`
	// Endpoints are in order: an invite's TCP and UDP port lists map onto
	// them by position within each protocol.
	Endpoints []Endpoint `json:"endpoints"`
	// Primary names the endpoint the friend's action uses.
	Primary string `json:"primary"`
	Action  Action `json:"action"`
	// Host and Friend are short instructions for each side.
	Host   string `json:"host"`
	Friend string `json:"friend"`
	// Reference is the upstream documentation the profile is based on.
	Reference string `json:"reference"`
	Status    string `json:"status"`
}

// Ports returns the profile's default ports for proto, in endpoint order.
func (p Profile) Ports(proto string) []uint16 {
	var out []uint16
	for _, e := range p.Endpoints {
		if e.Proto == proto {
			out = append(out, e.Port)
		}
	}
	return out
}

// PrimaryEndpoint returns the endpoint named by Primary.
func (p Profile) PrimaryEndpoint() Endpoint {
	for _, e := range p.Endpoints {
		if e.Name == p.Primary {
			return e
		}
	}
	return Endpoint{}
}

// primaryIndex is the primary endpoint's position among the endpoints of
// its protocol.
func (p Profile) primaryIndex() int {
	pe := p.PrimaryEndpoint()
	i := 0
	for _, e := range p.Endpoints {
		if e.Name == pe.Name {
			return i
		}
		if e.Proto == pe.Proto {
			i++
		}
	}
	return -1
}

// CheckOverride checks a host's replacement ports for one protocol. A list
// maps positionally onto the profile's endpoints of that protocol, so it
// must be just as long; an empty list removes them all.
func (p Profile) CheckOverride(proto string, ports []uint16) error {
	want := p.Ports(proto)
	if len(ports) == 0 || len(ports) == len(want) {
		return nil
	}
	if len(want) == 0 {
		return fmt.Errorf("%s shares no %s ports; to share other ports, use -app custom", p.Name, strings.ToUpper(proto))
	}
	names := []string{}
	for _, e := range p.Endpoints {
		if e.Proto == proto {
			names = append(names, e.Name)
		}
	}
	return fmt.Errorf("%s shares %d %s port(s) (%s), but %d were given; give one per endpoint in that order, or use -app custom for a different set",
		p.Name, len(want), strings.ToUpper(proto), strings.Join(names, ", "), len(ports))
}

// Fits reports whether concrete port lists have this profile's shape: for
// each protocol, one port per endpoint, or none when the host removed
// them.
func (p Profile) Fits(tcp, udp []uint16) bool {
	for proto, got := range map[string][]uint16{"tcp": tcp, "udp": udp} {
		if n := len(got); n != 0 && n != len(p.Ports(proto)) {
			return false
		}
	}
	return len(tcp)+len(udp) > 0
}

// PrimaryIn returns the primary endpoint's concrete port in lists that
// fit the profile. ok is false when they don't fit, or when the host
// removed the primary endpoint's protocol.
func (p Profile) PrimaryIn(tcp, udp []uint16) (port uint16, ok bool) {
	if !p.Fits(tcp, udp) {
		return 0, false
	}
	list := tcp
	if p.PrimaryEndpoint().Proto == "udp" {
		list = udp
	}
	i := p.primaryIndex()
	if i < 0 || i >= len(list) {
		return 0, false
	}
	return list[i], true
}

// URL is the address an ActionOpenURL profile opens, built locally from
// the friend's own listener and the catalog's path.
func (p Profile) URL(addr netip.AddrPort) string {
	return "http://" + addr.String() + p.Action.Path
}

var (
	profiles []Profile
	loadErr  error
	revision string
)

func init() {
	profiles, loadErr = load(catalogFS)
	if loadErr == nil {
		revision = revisionOf(profiles)
	}
}

// Revision identifies the catalog, so a program using the CLI can tell
// whether both use the same one. It is a hash of the parsed profiles as
// JSON, not of the files, so line endings and formatting don't change it;
// a change to Profile's fields does, which also changes what -json prints.
// It is "" when the catalog failed validation, and "" never counts as a
// match.
func Revision() string { return revision }

func revisionOf(ps []Profile) string {
	b, err := json.Marshal(ps)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:6])
}

// Err reports a catalog that failed validation. Its tests make that a
// build-time failure; at run time, every lookup then misses.
func Err() error { return loadErr }

// All returns the catalog, sorted by ID.
func All() []Profile { return slices.Clone(profiles) }

// Lookup returns the profile with id.
func Lookup(id string) (Profile, bool) {
	for _, p := range profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

func load(fsys fs.FS) ([]Profile, error) {
	files, err := fs.Glob(fsys, "catalog/*.json")
	if err != nil {
		return nil, err
	}
	var out []Profile
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		var p Profile
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if err := p.validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if base := strings.TrimSuffix(path.Base(f), ".json"); base != p.ID {
			return nil, fmt.Errorf("%s: file name doesn't match id %q", f, p.ID)
		}
		if slices.ContainsFunc(out, func(o Profile) bool { return o.ID == p.ID }) {
			return nil, fmt.Errorf("%s: duplicate id %q", f, p.ID)
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Profile) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (p Profile) validate() error {
	switch {
	case !ValidID(p.ID):
		return fmt.Errorf("invalid id %q", p.ID)
	case p.ID == Custom || p.ID == SelfTest:
		return fmt.Errorf("id %q is reserved", p.ID)
	case strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Edition) == "":
		return errors.New("name and edition are required")
	case strings.TrimSpace(p.Host) == "" || strings.TrimSpace(p.Friend) == "":
		return errors.New("host and friend instructions are required")
	case len(p.Endpoints) == 0:
		return errors.New("no endpoints")
	}
	names := map[string]bool{}
	pairs := map[string]bool{}
	for _, e := range p.Endpoints {
		switch {
		case !endpointRE.MatchString(e.Name):
			return fmt.Errorf("invalid endpoint name %q", e.Name)
		case names[e.Name]:
			return fmt.Errorf("endpoint %q listed twice", e.Name)
		case e.Proto != "tcp" && e.Proto != "udp":
			return fmt.Errorf("endpoint %q: protocol must be tcp or udp", e.Name)
		case e.Port == 0:
			return fmt.Errorf("endpoint %q: port is required", e.Name)
		}
		pair := fmt.Sprintf("%s/%d", e.Proto, e.Port)
		if pairs[pair] {
			return fmt.Errorf("endpoint %q repeats %s", e.Name, pair)
		}
		names[e.Name], pairs[pair] = true, true
	}
	if !names[p.Primary] {
		return fmt.Errorf("primary %q isn't one of the endpoints", p.Primary)
	}
	primary := p.PrimaryEndpoint()
	switch p.Action.Kind {
	case ActionSPT:
		if primary.Proto != "tcp" || p.Action.Path != "" {
			return errors.New("spt-launcher needs a TCP primary endpoint and no path")
		}
	case ActionOpenURL:
		if primary.Proto != "tcp" {
			return errors.New("open-url needs a TCP primary endpoint")
		}
		if err := checkURLPath(p.Action.Path); err != nil {
			return err
		}
	case ActionCopyAddress:
		if p.Action.Path != "" {
			return errors.New("copy-address takes no path")
		}
	default:
		return fmt.Errorf("unknown action %q", p.Action.Kind)
	}
	if l := p.Action.Launch; l != nil {
		if p.Action.Kind != ActionCopyAddress {
			return errors.New("launch goes with copy-address only")
		}
		if err := l.validate(); err != nil {
			return err
		}
	}
	ref, err := url.Parse(p.Reference)
	if err != nil || ref.Scheme != "https" || ref.Host == "" {
		return fmt.Errorf("reference %q must be an https URL", p.Reference)
	}
	if p.Status != StatusCandidate && p.Status != StatusTested {
		return fmt.Errorf("status %q must be %q or %q", p.Status, StatusCandidate, StatusTested)
	}
	return nil
}

// checkURLPath accepts only a plain absolute path, so the URL a friend
// sees always points at their own listener.
func checkURLPath(p string) error {
	u, err := url.Parse(p)
	switch {
	case err != nil:
		return fmt.Errorf("path %q: %w", p, err)
	case !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//"):
		return fmt.Errorf("path %q must start with a single /", p)
	case u.Scheme != "" || u.Host != "" || u.User != nil:
		return fmt.Errorf("path %q must not name a scheme or host", p)
	case strings.ContainsAny(p, " \t\r\n\\@"):
		return fmt.Errorf("path %q contains characters a path can't", p)
	}
	return nil
}
