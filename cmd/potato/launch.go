package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/thevariableK/Octo-Potato/internal/apps"
	"github.com/thevariableK/Octo-Potato/internal/lists"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

// Launch refusal codes, for join's stopped event and command acks.
const (
	// codeLaunchUnset: no program is set for the app (`potato launch set`).
	codeLaunchUnset = "launch-unset"
	// codeLaunchFailed: the program couldn't be started; the join ends.
	codeLaunchFailed = "launch-failed"
	// codeLaunchUnavailable: the invite isn't for an app potato can start.
	codeLaunchUnavailable = "launch-unavailable"
	// codeNotReady: the ports aren't forwarding yet.
	codeNotReady = "not-ready"
	// codeLaunchRunning: this join already started the app.
	codeLaunchRunning = "launch-running"
	// codeLaunchSettings: launch.json can't be read.
	codeLaunchSettings = "launch-settings"
)

// The messages of launch refusals and events never name a file: they reach
// the companion's window, and the paths are into the friend's home folder.
// `potato launch list` shows them in a terminal.

// launchConfigFile is where `potato launch set` keeps the programs the
// friend picked: the CLI's own app configuration.
func launchConfigFile() string { return filepath.Join(configDir(), "launch.json") }

const launchConfigVersion = 1

type launchConfig struct {
	Version int `json:"version"`
	// Executables maps an app ID to the program to start for it.
	Executables map[string]string `json:"executables"`
}

func readLaunchConfig() (launchConfig, error) {
	c := launchConfig{Version: launchConfigVersion, Executables: map[string]string{}}
	if configDir() == "" {
		return c, errors.New("no config folder found")
	}
	b, err := os.ReadFile(launchConfigFile())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	var f launchConfig
	if err := json.Unmarshal(b, &f); err != nil {
		return c, fmt.Errorf("%s can't be read (%v): fix or remove it", launchConfigFile(), err)
	}
	if f.Version != launchConfigVersion {
		return c, fmt.Errorf("%s is version %d, which this potato doesn't know: use the potato that wrote it", launchConfigFile(), f.Version)
	}
	if f.Executables != nil {
		c.Executables = f.Executables
	}
	return c, nil
}

func saveLaunchConfig(c launchConfig) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(launchConfigFile(), append(b, '\n'))
}

// launchable returns the catalog app id if potato can start it.
func launchable(id string) (apps.Profile, error) {
	p, ok := apps.Lookup(id)
	if !ok {
		return p, fmt.Errorf("unknown app %q; `potato launch` lists the ones potato can start", id)
	}
	if p.Action.Launch == nil {
		return p, fmt.Errorf("potato can't start %s; `potato launch` lists the ones it can", p.Name)
	}
	return p, nil
}

// executableFor is the program to start for p: set, and still a file.
func executableFor(p apps.Profile) (string, error) {
	c, err := readLaunchConfig()
	if err != nil {
		return "", &codedError{Code: codeLaunchSettings, Msg: "potato's launch settings (launch.json) can't be read: `potato launch list` says why", Err: err}
	}
	exe := c.Executables[p.ID]
	if exe == "" {
		return "", &codedError{Code: codeLaunchUnset, Msg: fmt.Sprintf(
			"no program is set to start %s: run `potato launch set %s <path to %s>`", p.Name, p.ID, exeName(p))}
	}
	if err := checkProgram(exe); err != nil {
		return "", &codedError{Code: codeLaunchFailed, Msg: fmt.Sprintf(
			"the program set for %s %s: run `potato launch set %s <path to %s>` again", p.Name, err, p.ID, exeName(p))}
	}
	return exe, nil
}

// checkProgram says what keeps exe from being run, without naming it.
func checkProgram(exe string) error {
	fi, err := os.Stat(exe)
	switch {
	case err != nil:
		return errors.New("is gone")
	case !fi.Mode().IsRegular():
		return errors.New("isn't a file")
	case runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0:
		return errors.New("isn't executable")
	}
	return nil
}

// exeName is the app's usual program name on this system: catalogs name
// the Windows file.
func exeName(p apps.Profile) string {
	if runtime.GOOS == "windows" {
		return p.Action.Launch.Executable
	}
	return strings.TrimSuffix(p.Action.Launch.Executable, ".exe")
}

// pathless is why starting a program failed, without the program's path:
// os and os/exec errors quote it, and it is the friend's own.
func pathless(err error) error {
	for {
		var pe *os.PathError
		var ee *exec.Error
		switch {
		case errors.As(err, &pe):
			err = pe.Err
		case errors.As(err, &ee):
			err = ee.Err
		default:
			return err
		}
	}
}

// runLaunchCmd is `potato launch`: which program potato starts for an app
// when a join asks it to (`potato join -launch`).
func runLaunchCmd(args []string, out io.Writer) error {
	verb := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "list":
		fs := flag.NewFlagSet("launch list", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "print the list as JSON, for programs (it holds paths: keep it out of logs)")
		fs.Parse(args)
		if fs.NArg() > 0 {
			return fmt.Errorf("launch list: unexpected argument %q", fs.Arg(0))
		}
		return listLaunches(out, *asJSON)
	case "set":
		if len(args) != 2 {
			return errors.New("usage: potato launch set <app> <program>")
		}
		p, err := launchable(args[0])
		if err != nil {
			return err
		}
		exe, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		if err := checkProgram(exe); err != nil {
			return fmt.Errorf("%s %s: give the path to %s", exe, err, exeName(p))
		}
		c, err := readLaunchConfig()
		if err != nil {
			return err
		}
		c.Executables[p.ID] = exe
		if err := saveLaunchConfig(c); err != nil {
			return err
		}
		if !strings.EqualFold(filepath.Base(exe), exeName(p)) {
			fmt.Fprintf(out, "note: %s is usually %s; potato starts the program you gave anyway.\n", p.Name, exeName(p))
		}
		fmt.Fprintf(out, "`potato join -launch` now starts %s for %s invites.\n", exe, p.Name)
		return nil
	case "clear":
		if len(args) != 1 {
			return errors.New("usage: potato launch clear <app>")
		}
		c, err := readLaunchConfig()
		if err != nil {
			return err
		}
		if _, ok := c.Executables[args[0]]; !ok {
			return fmt.Errorf("no program is set for %q", args[0])
		}
		delete(c.Executables, args[0])
		return saveLaunchConfig(c)
	}
	return fmt.Errorf("launch: unknown command %q (list, set or clear)", verb)
}

func listLaunches(out io.Writer, asJSON bool) error {
	c, err := readLaunchConfig()
	if err != nil {
		return err
	}
	l := lists.Launches{Schema: listSchema, Apps: []lists.Launch{}}
	for _, p := range apps.All() {
		if p.Action.Launch != nil {
			l.Apps = append(l.Apps, lists.Launch{App: p.ID, Name: p.Name, Executable: exeName(p), Path: c.Executables[p.ID]})
		}
	}
	if asJSON {
		return writeJSON(out, l)
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP\tNAME\tPROGRAM")
	for _, a := range l.Apps {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", a.App, a.Name, cmp.Or(a.Path, "(not set: potato launch set "+a.App+" <path to "+a.Executable+">)"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "\n`potato join -launch <invite>` starts the program once the ports forward; closing it ends the join.")
	return nil
}

// launchPrefix goes before the launch arguments: tests run their own
// binary as the application.
var launchPrefix []string

// gameLaunch starts and follows the application a join was asked to
// start. Starting is refused until the ports forward, and once a join has
// started it: one per join. The application's exit ends the join; a
// join that ends leaves it running.
type gameLaunch struct {
	ev *events
	// end ends the join: with nil when the application exits, with a
	// launch-failed error when it can't start.
	end func(error)

	mu     sync.Mutex
	app    *apps.Profile // nil: the invite's app can't be started
	addr   netip.AddrPort
	ready  bool
	closed bool
	cmd    *exec.Cmd
}

// setApp sets the invite's app, nil if potato can't start it.
func (g *gameLaunch) setApp(p *apps.Profile) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p != nil && p.Action.Launch != nil {
		g.app = p
	}
}

// setReady says the ports forward, and addr is the primary endpoint's.
func (g *gameLaunch) setReady(addr netip.AddrPort) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.addr, g.ready = addr, true
}

// close refuses later starts: the join is ending.
func (g *gameLaunch) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}

// start starts the application. ended, when set, is why the join must
// end: the application couldn't start. watch, when set, begins waiting for
// the started process to exit; the caller emits any command ack first so an
// immediate exit cannot emit exited/stopped ahead of the ack.
func (g *gameLaunch) start() (a answer, ended error, watch func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.closed:
		return answer{err: errors.New("potato is stopping"), code: codeStopping}, nil, nil
	case !g.ready:
		return answer{err: errors.New("the ports aren't forwarding yet"), code: codeNotReady}, nil, nil
	case g.app == nil:
		return answer{err: errors.New("this invite isn't for an app potato can start (`potato launch` lists them)"), code: codeLaunchUnavailable}, nil, nil
	case g.cmd != nil:
		return answer{err: fmt.Errorf("%s was started already", g.app.Name), code: codeLaunchRunning}, nil, nil
	}
	p := *g.app
	exe, err := executableFor(p)
	if err != nil {
		var ce *codedError
		errors.As(err, &ce)
		if ce.Code == codeLaunchFailed {
			return g.fail(p, ce), ce, nil
		}
		return answer{err: errors.New(ce.Msg), code: ce.Code}, nil, nil
	}
	cmd, err := startApp(exe, append(slices.Clone(launchPrefix), p.Action.Launch.Argv(g.addr)...))
	if err != nil {
		// Not the whole error: it names the program's path.
		why := pathless(err)
		ce := &codedError{Code: codeLaunchFailed, Msg: fmt.Sprintf("couldn't start %s: %v", p.Name, why), Err: why}
		return g.fail(p, ce), ce, nil
	}
	g.cmd = cmd
	log.Printf("started %s, connecting to %s; closing it ends this join, and stopping potato leaves it running", p.Name, g.addr)
	g.ev.emit(stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchStarted, App: p.ID})
	watch = func() {
		go func() {
			cmd.Wait()
			ev := stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchExited, App: p.ID}
			code := cmd.ProcessState.ExitCode()
			if code >= 0 {
				ev.Code = &code
			}
			log.Printf("%s exited (code %d); stopping the join", p.Name, code)
			g.ev.emit(ev)
			g.end(nil)
		}()
	}
	return answer{text: fmt.Sprintf("started %s; closing it ends this join", p.Name)}, nil, watch
}

// fail reports an application that couldn't start. The join then ends,
// so its ports are free for another try.
func (g *gameLaunch) fail(p apps.Profile, ce *codedError) answer {
	g.closed = true
	log.Printf("%s; stopping the join", ce.Msg)
	g.ev.emit(stream.Launch{Type: stream.TypeLaunch, State: stream.LaunchFailed, App: p.ID, Message: ce.Msg})
	return answer{err: errors.New(ce.Msg), code: ce.Code}
}

const joinHelp = `commands:
  launch    start the invite's app once the ports forward (` + "`potato launch`" + ` sets which program)
  test      run the built-in TCP and UDP check on a connection-test invite
  help      show this`

// command runs one join command line; ended and watch are as for start.
func (g *gameLaunch) command(line string, tester *joinTester) (a answer, ended error, watch func()) {
	f := strings.Fields(line)
	if len(f) == 0 {
		return answer{}, nil, nil
	}
	switch strings.ToLower(f[0]) {
	case "launch":
		return g.start()
	case "test":
		if tester == nil {
			return answer{err: errors.New("this invite isn't for a connection test"), code: codeTestUnavailable}, nil, nil
		}
		return tester.run(), nil, nil
	case "help", "?":
		return answer{text: joinHelp}, nil, nil
	}
	return answer{err: fmt.Errorf("unknown command %q; type help", f[0]), code: codeUnknownCommand}, nil, nil
}

// isTestCommand reports whether a stdin line asks for the connection test.
func isTestCommand(line string) bool {
	cmd, ok := parseCommand(line)
	f := strings.Fields(cmd.Line)
	return ok && len(f) > 0 && strings.EqualFold(f[0], "test")
}

// runJoinCommand runs one stdin line of `potato join -events json`. A
// command with an ID is answered by an ack event; one without is
// answered on w.
func runJoinCommand(line string, g *gameLaunch, tester *joinTester, ev *events, w io.Writer) {
	cmd, ok := parseCommand(line)
	if !ok {
		log.Printf("ignored a JSON line on stdin that isn't a command with an ID")
		return
	}
	a, ended, watch := g.command(cmd.Line, tester)
	if cmd.ID == "" {
		if s := a.String(); s != "" {
			fmt.Fprintln(w, s)
		}
	} else {
		ev.emit(newAck(cmd.ID, a))
	}
	if watch != nil {
		watch()
	}
	if ended != nil {
		g.end(ended)
	}
}
