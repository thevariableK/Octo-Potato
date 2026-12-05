package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"

	"github.com/thevariableK/Octo-Potato/internal/access"
	"github.com/thevariableK/Octo-Potato/internal/stream"
)

type fakeServer struct {
	connected    map[key.NodePublic]bool
	disconnected []key.NodePublic
}

func (f *fakeServer) DisconnectClient(k key.NodePublic) bool {
	f.disconnected = append(f.disconnected, k)
	was := f.connected[k]
	delete(f.connected, k)
	return was
}

func TestConsole(t *testing.T) {
	store, err := access.Load(filepath.Join(t.TempDir(), "friends.json"), false, writeFileAtomic)
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := key.NewNode().Public(), key.NewNode().Public()
	store.Allow(alice)
	store.Allow(bob)
	srv := &fakeServer{connected: map[key.NodePublic]bool{}}

	run := func(cmd string) string { return handleCommand(cmd, store, srv) }
	expect := func(cmd, want string) {
		t.Helper()
		if got := run(cmd); !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want it to contain %q", cmd, got, want)
		}
	}

	expect("list", "pending")
	expect("allow "+access.ID(alice)+" Alice Smith", "allowed Alice Smith")
	if !store.Allow(alice) {
		t.Fatal("allow didn't take effect")
	}
	srv.connected[alice] = true
	expect("kick alice smith", "kicked and blocked")
	if store.Allow(alice) {
		t.Fatal("kick didn't block")
	}
	if len(srv.disconnected) != 1 || srv.disconnected[0] != alice {
		t.Fatalf("disconnected %v, want alice", srv.disconnected)
	}
	expect("kick "+access.ID(bob), "blocked")
	expect("allow Alice Smith", "allowed Alice Smith") // undo by multi-word name
	if !store.Allow(alice) {
		t.Fatal("`allow <full name>` didn't undo the kick")
	}
	expect("allow "+access.ID(bob)+" Bob Jones", "allowed Bob Jones")
	expect("allow "+access.ID(bob)+" alice smith", "already called") // names stay unique
	expect("name "+access.ID(bob)[:6]+" Robert  Jones", "renamed Robert Jones ("+access.ID(bob)+")")
	expect("name robert jones Bob", "isn't an ID")
	expect("name "+access.ID(bob), "usage")
	expect("kick "+access.ID(bob), "blocked")
	expect("name "+access.ID(bob)+" Bob", "isn't an allowed friend")
	if store.Allow(bob) {
		t.Fatal("naming a blocked friend let them in")
	}
	expect("help", "name <id> <name>")
	expect("deny nobody", "error: no friend")
	expect("allow", "error: which friend")
	expect("dance", "unknown command")
	expect("help", "kick <id>")
	if got := run("   "); got != "" {
		t.Errorf("blank line produced %q", got)
	}
}

func TestKickWhenFriendsFileUnwritable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "friends.json")
	writable := true
	store, err := access.Load(path, false, func(p string, b []byte) error {
		if !writable {
			return os.ErrPermission
		}
		return writeFileAtomic(p, b)
	})
	if err != nil {
		t.Fatal(err)
	}
	k := key.NewNode().Public()
	store.Allow(k)
	if _, err := store.Approve(access.ID(k), "griefer"); err != nil {
		t.Fatal(err)
	}
	srv := &fakeServer{connected: map[key.NodePublic]bool{k: true}}
	writable = false
	out := handleCommand("kick griefer", store, srv)
	if !strings.Contains(out, "kicked") || !strings.Contains(out, "until potato restarts") {
		t.Fatalf("got %q", out)
	}
	if len(srv.disconnected) != 1 || store.Allow(k) {
		t.Fatal("kick didn't take effect when the friends file couldn't be saved")
	}
}

func TestParseCommand(t *testing.T) {
	for line, want := range map[string]struct {
		cmd stream.Command
		ok  bool
	}{
		"allow abc":                      {stream.Command{Line: "allow abc"}, true},
		"":                               {stream.Command{}, true},
		`{"id":"1","line":"list"}`:       {stream.Command{ID: "1", Line: "list"}, true},
		`  {"id":"2","line":""}`:         {stream.Command{ID: "2"}, true},
		`{"line":"list"}`:                {stream.Command{}, false},
		`{"id":7,"line":"list"}`:         {stream.Command{}, false},
		`{"id":"3","line":"list"`:        {stream.Command{}, false},
		`{"id":"4","line":"x","more":1}`: {stream.Command{ID: "4", Line: "x"}, true},
	} {
		if cmd, ok := parseCommand(line); cmd != want.cmd || ok != want.ok {
			t.Errorf("parseCommand(%q) = %+v, %v; want %+v, %v", line, cmd, ok, want.cmd, want.ok)
		}
	}
}

// fakeHost stands in for forward.HostTarget: it says which clients have
// connections open to the game server.
type fakeHost map[key.NodePublic]bool

func (f fakeHost) ClosePeer(k key.NodePublic) bool {
	was := f[k]
	delete(f, k)
	return was
}

// A kick closes a friend's connections to the game server, and counts as
// one even when the tunnel had already dropped them.
func TestKickClosesConnections(t *testing.T) {
	store, _ := access.Load("", true, nil)
	k := key.NewNode().Public()
	store.Allow(k)
	srv, host := &fakeServer{}, fakeHost{k: true}
	got := handleCommand("kick "+access.ID(k), store, kicker{srv: srv, host: host})
	if !strings.Contains(got, "kicked and blocked") {
		t.Fatalf("kick answered %q", got)
	}
	if host[k] || len(srv.disconnected) != 1 {
		t.Fatal("kick didn't disconnect the friend and close their connections")
	}
	if !store.Blocked(k) {
		t.Fatal("a kicked friend isn't blocked")
	}
}

func TestConsoleEOF(t *testing.T) {
	store, _ := access.Load("", false, nil)
	var out strings.Builder
	runConsole(strings.NewReader("list\n"), &out, store, &fakeServer{}, false, nil)
	if !strings.Contains(out.String(), "new friends can't be approved") {
		t.Fatalf("no warning when the console closed: %q", out.String())
	}
}

// scriptedPinger fails the first fails pings with err, then succeeds.
type scriptedPinger struct {
	fails int
	err   error
	calls int
}

func (p *scriptedPinger) Ping(ctx context.Context) (tailcat.PingResult, error) {
	p.calls++
	if p.calls <= p.fails {
		return tailcat.PingResult{}, p.err
	}
	return tailcat.PingResult{Latency: time.Millisecond}, nil
}

func TestWaitForHostRetries(t *testing.T) {
	old := pingRetryFloor
	pingRetryFloor = 10 * time.Millisecond
	defer func() { pingRetryFloor = old }()
	setupErr := errors.New("relay unreachable")
	timeout := fmt.Errorf("%w (last send error: x)", context.DeadlineExceeded)

	// Transient setup errors are retried.
	p := &scriptedPinger{fails: maxSetupFailures - 1, err: setupErr}
	if _, err := waitForHost(t.Context(), p, "abc", nil); err != nil {
		t.Fatal(err)
	}
	// Persistent setup errors are reported, not retried forever.
	p = &scriptedPinger{fails: 1 << 30, err: setupErr}
	if _, err := waitForHost(t.Context(), p, "abc", nil); err == nil || p.calls != maxSetupFailures {
		t.Fatalf("err = %v after %d calls, want an error after %d", err, p.calls, maxSetupFailures)
	}
	// Timeouts (host offline or not approved yet) wait indefinitely.
	p = &scriptedPinger{fails: 3 * maxSetupFailures, err: timeout}
	if _, err := waitForHost(t.Context(), p, "abc", nil); err != nil {
		t.Fatalf("gave up while waiting for approval: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := waitForHost(ctx, &scriptedPinger{fails: 1 << 30, err: setupErr}, "abc", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait returned %v", err)
	}
}

func TestClientKeyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	k1, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if k1.Public() != k2.Public() {
		t.Fatal("client ID changed between runs; host approvals would be lost")
	}
}

// Joins starting together all get the one ID that is saved.
func TestClientKeyRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	keys := make([]key.NodePublic, 8)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			k, err := loadOrCreateClientKey(path)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k.Public()
		})
	}
	wg.Wait()
	saved, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k != saved.Public() {
			t.Fatal("a join used an ID that wasn't saved")
		}
	}
}

// A first join waits for the key another join is creating, however long
// that join's write takes, and uses it.
func TestClientKeyWaitsForCreator(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	lock, err := tryLock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	type result struct {
		k   key.NodePrivate
		err error
	}
	got := make(chan result, 1)
	go func() {
		k, err := loadOrCreateClientKey(path)
		got <- result{k, err}
	}()
	// Longer than a busy share lock is waited for.
	time.Sleep(time.Duration(lockRetries+5) * lockRetryWait)
	want := key.NewNode()
	b, err := json.Marshal(clientKey{Node: want})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, b); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.k.Public() != want.Public() {
		t.Fatal("the waiting join made its own ID instead of using the one saved")
	}
}

// A creator that never finishes doesn't hang a join forever.
func TestClientKeyWaitEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	lock, err := tryLock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	old := clientKeyWait
	clientKeyWait = 100 * time.Millisecond
	defer func() { clientKeyWait = old }()
	if _, err := loadOrCreateClientKey(path); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Fatalf("got %v, want a try-again error", err)
	}
	if fileExists(path) {
		t.Fatal("a join made a key while another held the lock")
	}
}

// Where the lock can't be taken at all, a first join still gets a key,
// and later joins the same one.
func TestClientKeyWithoutLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	// A folder where the lock file goes: opening it fails, but not as
	// "locked".
	if err := os.Mkdir(path+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	k1, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := loadOrCreateClientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if k1.Public() != k2.Public() {
		t.Fatal("client ID changed between runs")
	}
}

// A client key name that exists but can't be read (a link to nothing)
// is an error, not a loop.
func TestClientKeyUnreadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-key.json")
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), path); err != nil {
		t.Skipf("can't make a symlink here: %v", err)
	}
	if _, err := loadOrCreateClientKey(path); err == nil {
		t.Fatal("a dangling client key link gave a key")
	}
}

// Only a stop asked for is a clean end: context.Canceled from elsewhere
// is a failure.
func TestStoppedOnPurpose(t *testing.T) {
	live := context.Background()
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var closed, open atomic.Bool
	closed.Store(true)
	stray := fmt.Errorf("dial: %w", context.Canceled)
	for _, c := range []struct {
		name   string
		err    error
		parent context.Context
		stdin  *atomic.Bool
		want   bool
	}{
		{"stray cancel", stray, live, &open, false},
		{"Ctrl+C", stray, gone, &open, true},
		{"stdin closed", stray, live, &closed, true},
		{"another error", errors.New("boom"), gone, &closed, false},
	} {
		if got := stoppedOnPurpose(c.err, c.parent, c.stdin); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
