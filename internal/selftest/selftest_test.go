package selftest

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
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
	if srv.TCPPort() != srv.UDPPort() || srv.TCPPort() < portBase || srv.TCPPort() >= portBase+portCount {
		t.Errorf("ports TCP %d, UDP %d: want one number from the preferred range", srv.TCPPort(), srv.UDPPort())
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

// The server answering comes from an invite, so a redirect is not followed:
// it could name anything the friend's PC can reach.
func TestProbeDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, pingBody)
	}))
	defer target.Close()
	host := httptest.NewServer(http.RedirectHandler(target.URL+"/reboot", http.StatusFound))
	defer host.Close()

	ok, _, msg := probeTCP(t.Context(), netip.MustParseAddrPort(host.Listener.Addr().String()))
	if ok || hits.Load() != 0 {
		t.Fatalf("ok %v, redirect target got %d requests", ok, hits.Load())
	}
	if !strings.Contains(msg, "302") {
		t.Errorf("error %q doesn't say what came back", msg)
	}
}

// Results name no addresses: not in errors either.
func TestProbeErrorsNameNoAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	ok, _, msg := probeTCP(t.Context(), netip.MustParseAddrPort(ln.Addr().String()))
	if ok || msg == "" || strings.Contains(msg, "127.0.0.1") || strings.Contains(msg, "http") {
		t.Fatalf("ok %v, error %q", ok, msg)
	}
}

// A test stopped partway is not a pass, even if what it sent came back.
func TestPartialBurstIsNotOK(t *testing.T) {
	r := Result{TCPOK: true, UDPSent: totalBurst - 4, UDPReceived: totalBurst - 4, UDPBigOK: true}
	if r.OK() {
		t.Error("a partial burst counts as a pass")
	}
	// An answer must match what was sent, not just its length.
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, src, err := echo.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			buf[n-1] ^= 0xff
			echo.WriteToUDPAddrPort(buf[:n], src)
		}
	}()
	sent, received, _, _, _, _ := probeUDP(t.Context(), netip.MustParseAddrPort(echo.LocalAddr().String()))
	if sent != totalBurst || received != 0 {
		t.Errorf("sent %d, accepted %d corrupted answers", sent, received)
	}
}

// One datagram too big for the server's buffer doesn't end it.
func TestUDPServerSurvivesHugePacket(t *testing.T) {
	srv, err := StartServer()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), srv.UDPPort())
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
	if err != nil {
		t.Fatal(err)
	}
	c.Write(make([]byte, 4096))
	c.Close()
	if _, received, _, _, _, msg := probeUDP(t.Context(), addr); received != totalBurst {
		t.Errorf("%d of %d came back after it (%s)", received, totalBurst, msg)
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
