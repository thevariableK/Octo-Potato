package selftest

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStartServerAndRunProbe(t *testing.T) {
	srv, err := StartServer()
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	var (
		mu   sync.Mutex
		seen []string
	)
	srv.SetOnActivity(func(kind string) {
		mu.Lock()
		seen = append(seen, kind)
		mu.Unlock()
	})

	tcpAddr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), srv.TCPPort())
	udpAddr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), srv.UDPPort())

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res := RunProbe(ctx, tcpAddr, udpAddr)
	if !res.OK() {
		t.Fatalf("RunProbe not OK: %+v (%s)", res, res.Summary())
	}
	if !res.TCPOK || res.UDPSent != totalBurst || res.UDPReceived != totalBurst || !res.UDPBigOK {
		t.Fatalf("unexpected probe result: %+v", res)
	}
	if !strings.Contains(res.Summary(), "TCP/HTTP OK") || !strings.Contains(res.Summary(), "20/20 received") || !strings.Contains(res.Summary(), "1000B OK") {
		t.Fatalf("unexpected summary: %q", res.Summary())
	}

	mu.Lock()
	gotSeen := strings.Join(seen, ",")
	mu.Unlock()
	if !strings.Contains(gotSeen, "TCP/HTTP") || !strings.Contains(gotSeen, "UDP") {
		t.Fatalf("expected TCP/HTTP and UDP activity callbacks, got %q", gotSeen)
	}
}

func TestHTTPStatusPageAndSafetyHeaders(t *testing.T) {
	srv, err := StartServer()
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	base := "http://" + netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), srv.TCPPort()).String()

	resp, err := client.Get(base + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'none'") {
		t.Errorf("CSP = %q", got)
	}
	if !strings.Contains(string(body), "Potato connection test: OK") || strings.Contains(strings.ToLower(string(body)), "<script") {
		t.Errorf("unexpected status body: %s", body)
	}

	// Non-GET and unknown paths are rejected cleanly.
	postResp, err := client.Post(base+"/", "text/plain", strings.NewReader("hi"))
	if err != nil {
		t.Fatalf("POST /: %v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST / status = %d, want 405", postResp.StatusCode)
	}

	missResp, err := client.Get(base + "/other")
	if err != nil {
		t.Fatalf("GET /other: %v", err)
	}
	missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /other status = %d, want 404", missResp.StatusCode)
	}
}

func TestUDPIgnoresStrayAndOversizePackets(t *testing.T) {
	srv, err := StartServer()
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(srv.UDPPort())})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Wrong magic and oversize (> MaxUDPPayload) must not be echoed.
	_, _ = c.Write([]byte("NOT_POTATO_123456"))
	big := make([]byte, MaxUDPPayload+10)
	copy(big, udpMagic)
	_, _ = c.Write(big)

	_ = c.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	buf := make([]byte, 2048)
	if n, err := c.Read(buf); err == nil {
		t.Fatalf("server echoed invalid packet (%d bytes)", n)
	}
}

func TestRunProbeFailureOnClosedPorts(t *testing.T) {
	// Reserve and immediately close ephemeral ports so nothing listens there.
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr := netip.MustParseAddrPort(tl.Addr().String())
	tl.Close()

	ul, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	udpAddr := netip.MustParseAddrPort(ul.LocalAddr().String())
	ul.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res := RunProbe(ctx, tcpAddr, udpAddr)
	if res.OK() {
		t.Fatalf("RunProbe unexpectedly OK on closed ports: %+v", res)
	}
	if res.TCPOK || res.TCPError == "" {
		t.Errorf("expected TCP failure, got ok=%v err=%q", res.TCPOK, res.TCPError)
	}
	if res.UDPReceived != 0 || !strings.Contains(res.Summary(), "failed") {
		t.Errorf("expected UDP failure summary, got %+v (%q)", res, res.Summary())
	}
}
