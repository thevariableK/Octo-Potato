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

	"github.com/thevariableK/Octo-Potato/internal/compat"
)

// A field-test report is what a tester saves after trying a share or a
// join, for the compatibility records: which builds ran on which system,
// what the window showed, and its log, with what identifies people or
// machines hidden. It is meant to be shared, so everything that came from
// runs is redacted before it is written, and the tester reads it before
// sharing (friends' names, say, can't be told from other words).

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

// SaveFieldReport asks where to save a field-test report and writes it.
// Its error never names the file.
func (s *PotatoService) SaveFieldReport() error {
	if s.deps.Reports == nil {
		return errors.New("this window can't save reports")
	}
	now := time.Now().UTC()
	text := s.fieldReport(now)
	path, err := s.deps.Reports.SaveReport("potato-report-" + now.Format("20060102-1504") + ".txt")
	if err != nil {
		return fmt.Errorf("couldn't ask where to save the report: %v", innermost(err))
	}
	if path == "" {
		return nil
	}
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

// fieldReport is the report as of now. Its header is the window's own
// facts; what came from runs (states, refusals, the log) is redacted.
func (s *PotatoService) fieldReport(now time.Time) string {
	cli := "not checked"
	if r, ok := s.deps.Runner.(cliInfo); ok {
		ctx, cancel := context.WithTimeout(context.Background(), capsTimeout)
		info, err := r.CLIInfo(ctx)
		cancel()
		if err != nil {
			cli = "couldn't check: " + err.Error()
		} else {
			cli = fmt.Sprintf("build %s, catalog %s, events %d", info.Build, info.Catalog, info.Events)
		}
	}

	s.mu.Lock()
	st := s.snapshotLocked()
	plan := s.joinPlan
	s.mu.Unlock()
	s.reportMu.Lock()
	lines := append([]reportLine(nil), s.reportLog...)
	s.reportMu.Unlock()

	var head, body strings.Builder
	head.WriteString("Potato field-test report\n")
	fmt.Fprintf(&head, "Saved: %s UTC\n", now.Format("2006-01-02 15:04"))
	fmt.Fprintf(&head, "Window: %s\n", compat.BuildVersion(version))
	fmt.Fprintf(&head, "potato.exe: %s\n", cli)
	fmt.Fprintf(&head, "System: %s (%s)\n\n", systemName(), runtime.GOARCH)
	head.WriteString("Fill this in, and read the rest before you share it: names you gave friends aren't hidden.\n")
	for _, q := range reportQuestions {
		fmt.Fprintf(&head, "- %s:\n", q)
	}
	head.WriteString("\n")

	fmt.Fprintf(&body, "Hosting: %s\n", tunnelSummary(st.Host))
	if r := st.HostRefusal; r != nil {
		fmt.Fprintf(&body, "  refused: %s (%s)\n", r.Title, r.Code)
	}
	join := tunnelSummary(st.Join)
	if p := plan.Profile; p != nil && st.Join.Phase != PhaseIdle {
		join += "; app " + p.ID
	}
	fmt.Fprintf(&body, "Joining: %s\n", join)
	if st.Join.LaunchApp != "" {
		fmt.Fprintf(&body, "  game: %s, %s\n", st.Join.LaunchApp, cmp.Or(st.Join.Launch, "not started"))
	}
	if r := st.JoinRefusal; r != nil {
		fmt.Fprintf(&body, "  refused: %s (%s)\n", r.Title, r.Code)
	}
	body.WriteString("\nLog (oldest first, times UTC):\n")
	for _, l := range lines {
		scope := l.scope
		if l.run != 0 {
			scope = fmt.Sprintf("%s #%d", l.scope, l.run)
		}
		fmt.Fprintf(&body, "%s  %-8s %s\n", l.at.Format("15:04:05"), scope, l.text)
	}
	return head.String() + redactReport(body.String(), reportNames())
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
// hides wherever they appear.
func reportNames() []string {
	var names []string
	for _, v := range []string{"USERNAME", "USER", "COMPUTERNAME", "USERDOMAIN"} {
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
	// Friend and host IDs, keys and digests: long runs of hex.
	hexIDPattern = regexp.MustCompile(`\b[0-9a-fA-F]{10,}\b`)
	// Home folders name their user. The name may have spaces, so all of
	// it up to the next separator goes, even when that is too much.
	homePattern = regexp.MustCompile(`(?i)(\b[a-z]:[\\/]+(?:users|documents and settings)[\\/]+|/home/|/Users/)[^\\/"'<>|\n]+`)
	// IP address candidates, which net.ParseIP confirms.
	ipv4Pattern = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	ipv6Pattern = regexp.MustCompile(`\[?[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}(?:%[0-9A-Za-z_.-]+)?\]?`)
)

// redactReport hides invites, tailcat addresses, IDs, home folders' user
// names, IP addresses other than loopback and unspecified ones, and names
// (case-insensitively, as words).
func redactReport(text string, names []string) string {
	text = redactInvites(text)
	text = tailcatAddrPattern.ReplaceAllString(text, "tc[hidden]")
	text = hexIDPattern.ReplaceAllString(text, "[id]")
	text = homePattern.ReplaceAllString(text, "${1}[user]")
	ip := func(m string) string {
		bare := strings.Trim(m, "[]")
		if i := strings.IndexByte(bare, '%'); i >= 0 {
			bare = bare[:i]
		}
		addr := net.ParseIP(bare)
		if addr == nil || addr.IsLoopback() || addr.IsUnspecified() {
			return m
		}
		return "[address]"
	}
	text = ipv6Pattern.ReplaceAllStringFunc(text, ip)
	text = ipv4Pattern.ReplaceAllStringFunc(text, ip)
	for _, n := range names {
		if len(n) < 3 {
			continue
		}
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(n) + `\b`)
		text = re.ReplaceAllString(text, "[name]")
	}
	return text
}
