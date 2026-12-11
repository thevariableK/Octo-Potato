package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// findBrowser locates a Chromium-based browser executable for headless UI tests.
// POTATO_TEST_BROWSER overrides discovery.
func findBrowser() string {
	if p := strings.TrimSpace(os.Getenv("POTATO_TEST_BROWSER")); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		return ""
	}
	for _, name := range []string{
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"microsoft-edge",
		"microsoft-edge-stable",
		"msedge",
		"chrome",
	} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			root := os.Getenv(env)
			if root == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
			)
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		candidates = []string{
			"/usr/bin/google-chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/usr/bin/microsoft-edge",
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

type cdpBrowser struct {
	cmd         *exec.Cmd
	userDataDir string
	conn        *websocket.Conn
	nextID      atomic.Int64

	waitOnce sync.Once
	waitCh   chan error

	mu      sync.Mutex
	pending map[int64]chan cdpResponse
	errors  []string
	closed  bool
	done    chan struct{}
}

type cdpResponse struct {
	Result json.RawMessage
	Err    error
}

type cdpWireMessage struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// browserStartTimeout is generous: a busy CI runner can take a while to
// start a browser it hasn't run before.
const browserStartTimeout = time.Minute

func startCDPBrowser(t *testing.T) *cdpBrowser {
	t.Helper()
	exe := findBrowser()
	if exe == "" {
		if os.Getenv("POTATO_TEST_BROWSER") != "" {
			t.Fatal("POTATO_TEST_BROWSER doesn't name a file")
		}
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("no Chromium/Edge browser found on CI runner")
		}
		t.Skip("no Chromium/Edge browser found; set POTATO_TEST_BROWSER to run")
	}

	userDataDir, err := os.MkdirTemp("", "potato-ui-cdp-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}

	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--remote-debugging-port=0",
		"--user-data-dir=" + userDataDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		// The pages are served from 127.0.0.1; nothing else resolves, so
		// the browser's own services aren't contacted either.
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		"--disable-extensions",
		"--disable-sync",
		"--disable-default-apps",
		"--mute-audio",
	}
	if runtime.GOOS == "linux" {
		args = append(args, "--disable-dev-shm-usage")
		// CI's runners don't allow the sandbox. It loads only our own page.
		if os.Getenv("GITHUB_ACTIONS") == "true" || os.Geteuid() == 0 {
			args = append(args, "--no-sandbox")
		}
	}
	args = append(args, "about:blank")

	cmd := exec.Command(exe, args...)
	// Windows can set __COMPAT_LAYER for programs started from some others,
	// and Edge then starts itself again without it and exits, leaving a
	// browser this test neither talks to nor stops.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, "__COMPAT_LAYER")
	})
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		t.Fatalf("StderrPipe: %v", err)
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(userDataDir)
		t.Fatalf("starting browser %s: %v", filepath.Base(exe), err)
	}
	// On Windows, it ends with the test even if the test is killed.
	if err := tieToCompanion(cmd); err != nil {
		t.Logf("the browser may outlive a killed test: %v", err)
	}

	b := &cdpBrowser{
		cmd:         cmd,
		userDataDir: userDataDir,
		waitCh:      make(chan error, 1),
		pending:     make(map[int64]chan cdpResponse),
		done:        make(chan struct{}),
	}
	b.startWaiter()

	portCh := make(chan string, 1)
	var said struct {
		sync.Mutex
		lines []string // the last few, to explain a failed start
	}
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 4096), 64*1024)
		for sc.Scan() {
			line := sc.Text()
			said.Lock()
			said.lines = append(said.lines, line)
			if len(said.lines) > 40 {
				said.lines = said.lines[1:]
			}
			said.Unlock()
			if i := strings.Index(line, "DevTools listening on ws://"); i >= 0 {
				raw := strings.TrimSpace(line[i+len("DevTools listening on "):])
				if u, uerr := url.Parse(raw); uerr == nil && u.Port() != "" {
					select {
					case portCh <- u.Port():
					default:
					}
				}
			}
		}
	}()

	browserSaid := func() string {
		said.Lock()
		defer said.Unlock()
		return strings.Join(said.lines, "\n")
	}

	var port string
	select {
	case port = <-portCh:
	case err := <-b.waitCh:
		_ = os.RemoveAll(userDataDir)
		t.Fatalf("browser exited before DevTools became ready: %v\n%s", err, browserSaid())
	case <-time.After(browserStartTimeout):
		b.close()
		t.Fatalf("timed out waiting for DevTools listening port; the browser said:\n%s", browserSaid())
	}

	wsURL, err := discoverPageWS(port)
	if err != nil {
		b.close()
		t.Fatalf("discovering DevTools page target: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		b.close()
		t.Fatalf("websocket.Dial(%s): %v", wsURL, err)
	}
	conn.SetReadLimit(4 << 20)
	b.conn = conn
	t.Cleanup(b.close)

	go b.readLoop()

	for _, method := range []string{"Page.enable", "Runtime.enable", "Log.enable"} {
		if _, err := b.call(ctx, method, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	return b
}

func (b *cdpBrowser) startWaiter() {
	b.waitOnce.Do(func() {
		go func() {
			b.waitCh <- b.cmd.Wait()
		}()
	})
}

func discoverPageWS(port string) (string, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	listURL := fmt.Sprintf("http://127.0.0.1:%s/json/list", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(listURL)
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			decErr := json.NewDecoder(resp.Body).Decode(&targets)
			resp.Body.Close()
			if decErr == nil {
				for _, tgt := range targets {
					if tgt.Type == "page" && tgt.WebSocketDebuggerURL != "" {
						return tgt.WebSocketDebuggerURL, nil
					}
				}
			}
		}
		// Fallback: ask DevTools to open a fresh about:blank page if none was listed.
		req, _ := http.NewRequest(http.MethodPut, fmt.Sprintf("http://127.0.0.1:%s/json/new?about:blank", port), nil)
		if resp, err := client.Do(req); err == nil {
			var tgt struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&tgt)
			resp.Body.Close()
			if tgt.WebSocketDebuggerURL != "" {
				return tgt.WebSocketDebuggerURL, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "", errors.New("no page target became available")
}

func (b *cdpBrowser) readLoop() {
	defer close(b.done)
	defer func() {
		b.mu.Lock()
		b.closed = true
		for id, ch := range b.pending {
			ch <- cdpResponse{Err: errors.New("browser websocket closed")}
			delete(b.pending, id)
		}
		b.mu.Unlock()
	}()

	for {
		_, data, err := b.conn.Read(context.Background())
		if err != nil {
			return
		}
		var msg cdpWireMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != 0 {
			b.mu.Lock()
			ch := b.pending[msg.ID]
			delete(b.pending, msg.ID)
			b.mu.Unlock()
			if ch != nil {
				if msg.Error != nil {
					ch <- cdpResponse{Err: fmt.Errorf("cdp %d: %s", msg.Error.Code, msg.Error.Message)}
				} else {
					ch <- cdpResponse{Result: msg.Result}
				}
			}
			continue
		}
		b.recordEvent(msg.Method, msg.Params)
	}
}

func (b *cdpBrowser) recordEvent(method string, params json.RawMessage) {
	switch method {
	case "Runtime.exceptionThrown":
		var ev struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				Exception *struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &ev) == nil {
			msg := ev.ExceptionDetails.Text
			if ev.ExceptionDetails.Exception != nil && ev.ExceptionDetails.Exception.Description != "" {
				msg = ev.ExceptionDetails.Exception.Description
			}
			b.addError("exception: " + msg)
		}
	case "Runtime.consoleAPICalled":
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &ev) == nil && ev.Type == "error" {
			var parts []string
			for _, a := range ev.Args {
				switch {
				case a.Description != "":
					parts = append(parts, a.Description)
				case a.Value != nil:
					parts = append(parts, fmt.Sprint(a.Value))
				}
			}
			b.addError("console.error: " + strings.Join(parts, " "))
		}
	case "Log.entryAdded":
		var ev struct {
			Entry struct {
				Level  string `json:"level"`
				Source string `json:"source"`
				Text   string `json:"text"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &ev) == nil && ev.Entry.Level == "error" {
			b.addError(fmt.Sprintf("log(%s): %s", ev.Entry.Source, ev.Entry.Text))
		}
	}
}

func (b *cdpBrowser) addError(msg string) {
	b.mu.Lock()
	b.errors = append(b.errors, msg)
	b.mu.Unlock()
}

func (b *cdpBrowser) takeErrors() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := append([]string(nil), b.errors...)
	b.errors = nil
	return out
}

func (b *cdpBrowser) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := b.nextID.Add(1)
	req := struct {
		ID     int64  `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{ID: id, Method: method, Params: params}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	ch := make(chan cdpResponse, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, errors.New("browser websocket closed")
	}
	b.pending[id] = ch
	b.mu.Unlock()

	if err := b.conn.Write(ctx, websocket.MessageText, payload); err != nil {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, err
	}

	select {
	case resp := <-ch:
		return resp.Result, resp.Err
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (b *cdpBrowser) setViewport(t *testing.T, width, height int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := b.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	})
	if err != nil {
		t.Fatalf("setViewport(%dx%d): %v", width, height, err)
	}
}

func (b *cdpBrowser) navigate(t *testing.T, targetURL string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := b.call(ctx, "Page.navigate", map[string]any{"url": targetURL})
	if err != nil {
		t.Fatalf("Page.navigate(%s): %v", targetURL, err)
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if json.Unmarshal(res, &nav) == nil && nav.ErrorText != "" {
		t.Fatalf("Page.navigate(%s): %s", targetURL, nav.ErrorText)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var ready bool
		if err := b.evalErr(`document.readyState === 'complete' && window.__testReady === true`, &ready); err == nil && ready {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s to finish initial render (errors: %v)", targetURL, b.takeErrors())
}

func (b *cdpBrowser) eval(t *testing.T, expr string, out any) {
	t.Helper()
	if err := b.evalErr(expr, out); err != nil {
		t.Fatalf("eval failed: %v\nexpr: %s", err, expr)
	}
}

func (b *cdpBrowser) evalErr(expr string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := b.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		return err
	}
	var evalRes struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &evalRes); err != nil {
		return err
	}
	if evalRes.ExceptionDetails != nil {
		msg := evalRes.ExceptionDetails.Text
		if evalRes.ExceptionDetails.Exception != nil && evalRes.ExceptionDetails.Exception.Description != "" {
			msg = evalRes.ExceptionDetails.Exception.Description
		}
		return fmt.Errorf("js exception: %s", msg)
	}
	if out != nil && len(evalRes.Result.Value) > 0 {
		return json.Unmarshal(evalRes.Result.Value, out)
	}
	return nil
}

func (b *cdpBrowser) close() {
	if b.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = b.call(ctx, "Browser.close", nil)
		cancel()
		_ = b.conn.CloseNow()
		select {
		case <-b.done:
		case <-time.After(time.Second):
		}
	}
	if b.cmd != nil && b.cmd.Process != nil {
		select {
		case <-b.waitCh:
		case <-time.After(3 * time.Second):
			_ = b.cmd.Process.Kill()
			select {
			case <-b.waitCh:
			case <-time.After(2 * time.Second):
			}
		}
	}
	if b.userDataDir != "" {
		// The browser's child processes can hold files open for a while
		// after it exits.
		for range 50 {
			if err := os.RemoveAll(b.userDataDir); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}
