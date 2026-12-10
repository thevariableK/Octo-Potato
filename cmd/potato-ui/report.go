package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thevariableK/Octo-Potato/internal/compat"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// A field-test report is what a tester saves after trying a share or a
// join, for the compatibility records: which builds ran on which system,
// what the window showed, and its log, with what identifies people or
// machines hidden. It is meant to be shared, so everything that came from
// runs is redacted before it is written, and the tester reads it before
// sharing (names of friends and shares, say, can't be told from other
// words).

// ReportSaver asks where to save a report, suggesting name. It returns ""
// when the user cancels.
type ReportSaver interface {
	SaveReport(name string) (string, error)
}

// cliInfo is what a runner can say about the potato executable it runs.
type cliInfo interface {
	CLIInfo(ctx context.Context) (compat.Info, error)
}

// reportLogSize is how many log lines a report keeps: the latest.
const reportLogSize = 1000

// maxWindowLine bounds a line the page asks to keep.
const maxWindowLine = 500

// reportLine is a log line as the window showed it, and when.
type reportLine struct {
	at    time.Time
	scope string
	run   int64
	text  string
}

// systemName says which operating system this is, as precisely as the
// report needs; report_windows.go makes it the Windows version.
var systemName = func() string { return runtime.GOOS }

// remember keeps a log line for a report. It has its own lock: lines are
// logged both with and without s.mu held.
func (s *PotatoService) remember(scope string, run int64, message string) {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	if len(s.reportLog) == reportLogSize {
		s.reportLog = append(s.reportLog[:0], s.reportLog[1:]...)
	}
	s.reportLog = append(s.reportLog, reportLine{at: time.Now().UTC(), scope: scope, run: run, text: message})
}

// RememberLog keeps a line the page logs itself (why a button failed) for
// a report, and returns it as the page should show it: without the user
// names in home folders, like every line in the log (see hideHomes).
func (s *PotatoService) RememberLog(scope, message string) string {
	if scope != "host" && scope != "join" {
		scope = "ui"
	}
	message = hideHomes(message)
	kept := message
	if len(kept) > maxWindowLine {
		kept = strings.ToValidUTF8(kept[:maxWindowLine], "")
	}
	s.remember(scope, 0, kept)
	return message
}

// hideHomes hides the user name in home folder paths, and the machine in
// network paths, in text bound for the window: errors and potato's log
// lines can name files, and people share pictures of the window. Reports
// hide more (see redactReport).
func hideHomes(text string) string {
	text = homePattern.ReplaceAllString(text, "${1}[user]")
	return uncPattern.ReplaceAllString(text, `\\[host]\`)
}

// SaveFieldReport asks where to save a field-test report and writes it.
// Its error never names the file.
func (s *PotatoService) SaveFieldReport() error {
	if s.deps.Reports == nil {
		return errors.New("this window can't save reports")
	}
	// The dialog first: the report may wait on checking potato.exe.
	path, err := s.deps.Reports.SaveReport("potato-report-" + time.Now().UTC().Format("20060102-1504") + ".txt")
	if err != nil {
		return fmt.Errorf("couldn't ask where to save the report: %v", innermost(err))
	}
	if path == "" {
		return nil
	}
	text := s.fieldReport(time.Now().UTC())
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return fmt.Errorf("couldn't save the report: %v", innermost(err))
	}
	s.emitLog("ui", 0, "saved a field-test report; read it before you share it")
	return nil
}

// reportQuestions are what the tester adds: what the window can't know.
var reportQuestions = []string{
	"Task (host or join, which app, one machine or two)",
	"Application and build (standalone, Steam, server version)",
	"Custom settings (ports, server address)",
	"Network (home, mobile, VPN; direct or relayed, from the log)",
	"Result (worked, failed, partly) and anything that surprised you",
}

// fieldReport is the report as of now. Its header and labels are the
// window's own; what came from runs (states, refusals, log text) is
// redacted.
func (s *PotatoService) fieldReport(now time.Time) string {
	// The build potato.exe reports is a fact about the program, like the
	// window's own, and stays as it is: a CI build's commit and the
	// catalog revision would look like IDs to the redaction. A failed
	// check's message is redacted.
	cli, cliChecked := "not checked", false
	if r, ok := s.deps.Runner.(cliInfo); ok {
		ctx, cancel := context.WithTimeout(context.Background(), capsTimeout)
		info, err := r.CLIInfo(ctx)
		cancel()
		if err != nil {
			cli = "couldn't check: " + err.Error()
		} else {
			cli = fmt.Sprintf("build %s, catalog %s, events %d", info.Build, info.Catalog, info.Events)
			cliChecked = true
		}
	}

	s.mu.Lock()
	st := s.snapshotLocked()
	plan := s.joinPlan
	s.mu.Unlock()
	s.reportMu.Lock()
	lines := append([]reportLine(nil), s.reportLog...)
	s.reportMu.Unlock()

	names := reportNames()
	red := func(text string) string { return redactReport(text, names) }
	var b strings.Builder
	b.WriteString("Potato field-test report\n")
	fmt.Fprintf(&b, "Saved: %s UTC\n", now.Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "Window: %s\n", compat.BuildVersion(version))
	if !cliChecked {
		cli = red(cli)
	}
	fmt.Fprintf(&b, "potato.exe: %s\n", cli)
	fmt.Fprintf(&b, "System: %s (%s)\n\n", systemName(), runtime.GOARCH)
	b.WriteString("Fill this in, and read the rest before you share it: names you gave friends and shares aren't hidden.\n")
	for _, q := range reportQuestions {
		fmt.Fprintf(&b, "- %s:\n", q)
	}
	b.WriteString("\n")

	host := tunnelSummary(st.Host)
	if st.Host.SelfTest && st.Host.Run != 0 && st.Host.Phase != PhaseIdle {
		host += "; app selftest"
	}
	fmt.Fprintf(&b, "Hosting: %s\n", red(host))
	if r := st.HostRefusal; r != nil {
		fmt.Fprintf(&b, "  refused: %s\n", red(r.Title+" ("+r.Code+")"))
	}
	if paths := friendPaths(st.Friends); paths != "" {
		fmt.Fprintf(&b, "  friends connected: %s\n", paths)
	}
	join := tunnelSummary(st.Join)
	if st.Join.Run != 0 && st.Join.Phase != PhaseIdle {
		switch {
		case plan.Profile != nil:
			join += "; app " + plan.Profile.ID
		case plan.IsSelfTest():
			join += "; app selftest"
		}
	}
	fmt.Fprintf(&b, "Joining: %s\n", red(join))
	if st.Join.LaunchApp != "" {
		// Launch is what potato's own launch did: a game started some
		// other way still reads as not launched.
		fmt.Fprintf(&b, "  game: %s\n", red(st.Join.LaunchApp+", "+cmp.Or(st.Join.Launch, "not launched by potato")))
	}
	if st.Join.Quality != "" && st.Join.Phase == PhaseReady {
		fmt.Fprintf(&b, "  connection: %s\n", red(st.Join.Quality))
	}
	if st.Join.TestResult != "" && st.Join.Phase == PhaseReady {
		fmt.Fprintf(&b, "  test: %s\n", red(st.Join.TestResult))
	}
	if r := st.JoinRefusal; r != nil {
		fmt.Fprintf(&b, "  refused: %s\n", red(r.Title+" ("+r.Code+")"))
	}
	b.WriteString("\nLog (oldest first, times UTC):\n")
	for _, l := range lines {
		scope, text := l.scope, l.text
		if l.run != 0 {
			// A run's line is potato's: drop its local time, which would
			// read as a second, different time beside the report's.
			scope = fmt.Sprintf("%s #%d", l.scope, l.run)
			text = cliTimePattern.ReplaceAllString(text, "")
		}
		fmt.Fprintf(&b, "%s  %-8s %s\n", l.at.Format("15:04:05"), scope, red(text))
	}
	return b.String()
}

func tunnelSummary(t TunnelState) string {
	out := cmp.Or(t.Phase, PhaseIdle)
	if t.Run != 0 {
		out += fmt.Sprintf(" #%d", t.Run)
	}
	if t.Message != "" {
		out += ": " + t.Message
	}
	return out
}

// reportNames are this machine's and its user's names, which a report
// hides wherever they appear. A variable for tests.
var reportNames = func() []string {
	var names []string
	for _, v := range []string{"USERNAME", "USER", "COMPUTERNAME", "USERDOMAIN", "USERDNSDOMAIN"} {
		names = append(names, os.Getenv(v))
	}
	if h, err := os.Hostname(); err == nil {
		names = append(names, h, strings.SplitN(h, ".", 2)[0])
	}
	return names
}

var (
	// Tailcat addresses carry the host's key: an invite without its link.
	tailcatAddrPattern = regexp.MustCompile(`\btc[A-Za-z0-9_-]{20,}`)
	// Friend and host IDs are 10 hex digits; keys and digests are longer.
	// A CI build ("ci-" and its commit) is matched whole, so it can be
	// told from an ID.
	hexIDPattern = regexp.MustCompile(`\b(?:ci-)?[0-9a-fA-F]{10,}\b`)
	// cliTimePattern is the local time potato starts its log lines with.
	// The report has its own, in UTC.
	cliTimePattern = regexp.MustCompile(`^\d\d:\d\d:\d\d `)
	// Home folders name their user. The name may have spaces and
	// apostrophes, so all of it up to the next separator goes, even when
	// that is too much; a quote followed by a space or punctuation ends it.
	homePattern = regexp.MustCompile(`(?i)(\b[a-z]:[\\/]+(?:users|documents and settings)[\\/]+|/home/|/Users/)(?:[^\\/"'<>|\n]|'[^\s\\/"'<>|,.;:)\]])+`)
	// UNC paths name a machine.
	uncPattern = regexp.MustCompile(`\\\\[^\\/\s"'<>|]+\\`)
	// IP address candidates, which net.ParseIP confirms. An IPv4
	// candidate is every run of digits and dots, so one written next to
	// other text is still found; IPv4 goes first, so an IPv4-mapped
	// IPv6 address loses its IPv4 part whole.
	ipv4Pattern = regexp.MustCompile(`[0-9][0-9.]*[0-9]`)
	ipv6Pattern = regexp.MustCompile(`\[?[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}(?:%[0-9A-Za-z_.-]+)?\]?`)
)

// redactReport hides names (case-insensitively, as whole words in any
// script), invites, tailcat addresses, IDs, home folders' user names, UNC
// machine names, and IP addresses other than loopback and unspecified
// ones.
func redactReport(text string, names []string) string {
	text = redactInvites(text)
	text = tailcatAddrPattern.ReplaceAllString(text, "tc[hidden]")
	for _, n := range names {
		text = redactName(text, n)
	}
	text = hexIDPattern.ReplaceAllStringFunc(text, func(m string) string {
		// A CI build names its commit, which is what the report is for.
		hex, ci := strings.CutPrefix(m, "ci-")
		if ci && len(hex) == 40 {
			return m
		}
		// A long run of decimal digits is a count, not a digest.
		if len(hex) > 10 && strings.Trim(hex, "0123456789") == "" {
			return m
		}
		if ci {
			return "ci-[id]"
		}
		return "[id]"
	})
	text = homePattern.ReplaceAllString(text, "${1}[user]")
	text = uncPattern.ReplaceAllString(text, `\\[host]\`)
	ip := func(m string) string {
		prefix, suffix := "", ""
		bare := m
		if strings.HasPrefix(bare, "[") && strings.HasSuffix(bare, "]") {
			bare = bare[1 : len(bare)-1]
		} else {
			// A lone bracket opens or closes a list around the address
			// ("[2001:db8::1 2001:db8::2]", as Go prints a slice), or the
			// zone stopped the match early ("[fe80::1%Ethernet 2]"): it
			// stays in the output.
			if strings.HasPrefix(bare, "[") {
				prefix, bare = "[", bare[1:]
			}
			if strings.HasSuffix(bare, "]") {
				suffix, bare = "]", bare[:len(bare)-1]
			}
			// ipv6Pattern can greedily include a colon from a surrounding
			// label ("peer:2001:db8::17") or Go error separator
			// ("2001:db8::17: connection refused"); peel a single edge
			// colon when it isn't part of "::" and keep it in the output.
			// Not beside a bracket: "[::ffff:" is what's left of a mapped
			// address whose IPv4 part is already hidden, and "::ffff"
			// would parse.
			if prefix == "" && strings.HasPrefix(bare, ":") && (!strings.HasPrefix(bare, "::") || strings.HasPrefix(bare, ":::")) {
				prefix, bare = ":", bare[1:]
			}
			if suffix == "" && prefix != "[" && strings.HasSuffix(bare, ":") && (!strings.HasSuffix(bare, "::") || strings.HasSuffix(bare, ":::")) {
				suffix, bare = ":", bare[:len(bare)-1]
			}
		}
		if i := strings.IndexByte(bare, '%'); i >= 0 {
			bare = bare[:i]
		}
		addr := net.ParseIP(bare)
		if addr == nil || addr.IsLoopback() || addr.IsUnspecified() {
			return m
		}
		return prefix + "[address]" + suffix
	}
	text = ipv4Pattern.ReplaceAllStringFunc(text, ip)
	text = ipv6Pattern.ReplaceAllStringFunc(text, ip)
	return text
}

// redactName hides name wherever it is a whole word: not inside a longer
// one, in any script. Go's \b knows only ASCII words, so the edges are
// checked here.
func redactName(text, name string) string {
	if utf8.RuneCountInString(name) < 3 {
		return text
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(name))
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		after, _ := utf8.DecodeRuneInString(text[m[1]:])
		if word(before) || word(after) {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString("[name]")
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

// friendPaths counts the friends whose tunnel is up, by path, without
// saying who: "2 (1 direct, 1 relayed)".
func friendPaths(friends []FriendRow) string {
	var direct, relayed int
	for _, f := range friends {
		switch f.Path {
		case stream.PathDirect:
			direct++
		case stream.PathRelayed:
			relayed++
		}
	}
	if direct+relayed == 0 {
		return ""
	}
	return fmt.Sprintf("%d (%d direct, %d relayed)", direct+relayed, direct, relayed)
}
