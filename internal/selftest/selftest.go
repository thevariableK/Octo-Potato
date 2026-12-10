// Package selftest runs a built-in loopback connection check for potato.
//
// The host starts a temporary HTTP-over-TCP status/ping server and a
// rate-limited UDP echo server on 127.0.0.1. A friend's potato runs a probe
// against its own forwarded 127.0.0.1 endpoints (exercising the real local
// listeners, WireGuard tunnel, NAT/DERP path, and host forwarder) and can also
// open the HTTP status page in a browser.
package selftest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	// MaxUDPPayload matches tailcat.MaxUDPPayload so the echo server never
	// generates datagrams larger than the tunnel can carry.
	MaxUDPPayload = 1232

	udpMagic    = "PTST0001"
	pingBody    = "potato-selftest-ok\n"
	smallSize   = 64
	bigSize     = 1000
	smallCount  = 10
	bigCount    = 10
	totalBurst  = smallCount + bigCount
	burstGap    = 25 * time.Millisecond
	waitAfterTx = 1200 * time.Millisecond
	udpRateCap  = 200
	notifyEvery = 5 * time.Second
)

const statusHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Potato Connection Test</title>
  <style>
    body { font-family: system-ui, sans-serif; background: #121016; color: #f6eef2; margin: 0; padding: 32px; }
    main { max-width: 520px; margin: 0 auto; padding: 24px; border: 1px solid #493241; background: #1b1520; }
    h1 { margin: 0 0 10px; font-size: 20px; color: #8ce8a2; }
    p { margin: 8px 0 0; line-height: 1.5; color: #d7c3ce; }
  </style>
</head>
<body>
  <main>
    <h1>Potato connection test: OK</h1>
    <p>Your browser reached the host over TCP/HTTP through the potato tunnel.</p>
    <p>You can close this tab or run the automated TCP and UDP check in potato.</p>
  </main>
</body>
</html>
`

// Server is a loopback HTTP-over-TCP and UDP echo target for connection tests.
type Server struct {
	tcpLn   net.Listener
	udpConn *net.UDPConn
	httpSrv *http.Server

	notifyMu   sync.Mutex
	onActivity func(kind string)
	lastNote   map[string]time.Time

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// StartServer binds loopback TCP and UDP listeners on ephemeral ports and starts
// serving the connection test endpoints.
func StartServer() (*Server, error) {
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("selftest tcp listen: %w", err)
	}
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		tcpLn.Close()
		return nil, fmt.Errorf("selftest udp listen: %w", err)
	}

	s := &Server{
		tcpLn:    tcpLn,
		udpConn:  udpConn,
		lastNote: make(map[string]time.Time),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.WriteString(w, statusHTML)
		s.notify("HTTP")
	})
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, pingBody)
		s.notify("TCP/HTTP")
	})

	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    4096,
	}

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		_ = s.httpSrv.Serve(tcpLn)
	}()
	go func() {
		defer s.wg.Done()
		s.serveUDP()
	}()
	return s, nil
}

// TCPPort returns the loopback TCP port the HTTP server listens on.
func (s *Server) TCPPort() uint16 {
	return uint16(s.tcpLn.Addr().(*net.TCPAddr).Port)
}

// UDPPort returns the loopback UDP port the echo server listens on.
func (s *Server) UDPPort() uint16 {
	return uint16(s.udpConn.LocalAddr().(*net.UDPAddr).Port)
}

// SetOnActivity registers a callback invoked when a friend hits HTTP, TCP/HTTP,
// or UDP. Calls for the same kind are rate-limited to at most once every 5 seconds.
func (s *Server) SetOnActivity(fn func(kind string)) {
	s.notifyMu.Lock()
	s.onActivity = fn
	s.notifyMu.Unlock()
}

func (s *Server) notify(kind string) {
	now := time.Now()
	s.notifyMu.Lock()
	cb := s.onActivity
	if cb == nil {
		s.notifyMu.Unlock()
		return
	}
	last := s.lastNote[kind]
	if !last.IsZero() && now.Sub(last) < notifyEvery {
		s.notifyMu.Unlock()
		return
	}
	s.lastNote[kind] = now
	s.notifyMu.Unlock()
	cb(kind)
}

func (s *Server) serveUDP() {
	buf := make([]byte, 2048)
	windowStart := time.Now()
	count := 0
	for {
		n, src, err := s.udpConn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		now := time.Now()
		if now.Sub(windowStart) >= time.Second {
			windowStart = now
			count = 0
		}
		if count >= udpRateCap {
			continue
		}
		if n < len(udpMagic)+4 || n > MaxUDPPayload {
			continue
		}
		if string(buf[:len(udpMagic)]) != udpMagic {
			continue
		}
		count++
		if _, err := s.udpConn.WriteToUDPAddrPort(buf[:n], src); err != nil && errors.Is(err, net.ErrClosed) {
			return
		}
		s.notify("UDP")
	}
}

// Close shuts down the HTTP and UDP servers and waits for their goroutines.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = s.httpSrv.Shutdown(ctx)
		cancel()
		_ = s.httpSrv.Close()
		if uerr := s.udpConn.Close(); err == nil && uerr != nil && !errors.Is(uerr, net.ErrClosed) {
			err = uerr
		}
		s.wg.Wait()
	})
	return err
}

// Result is the outcome of a client-side connection test probe.
type Result struct {
	TCPOK       bool
	TCPMs       int64
	TCPError    string
	UDPSent     int
	UDPReceived int
	UDPBigOK    bool
	UDPAvgMs    int64
	UDPJitterMs int64
	UDPError    string
}

// OK reports whether TCP/HTTP succeeded and all UDP packets (including 1000B
// payloads) came back intact.
func (r Result) OK() bool {
	return r.TCPOK && r.UDPSent > 0 && r.UDPReceived == r.UDPSent && r.UDPBigOK
}

// Summary formats r as a single-line human-readable check result.
func (r Result) Summary() string {
	var tcpPart string
	if r.TCPOK {
		tcpPart = fmt.Sprintf("TCP/HTTP OK (%d ms)", r.TCPMs)
	} else {
		msg := r.TCPError
		if msg == "" {
			msg = "failed"
		}
		tcpPart = fmt.Sprintf("TCP/HTTP failed (%s)", msg)
	}

	var udpPart string
	switch {
	case r.UDPError != "" && r.UDPReceived == 0:
		udpPart = fmt.Sprintf("UDP failed (%s)", r.UDPError)
	case r.UDPReceived == 0:
		udpPart = fmt.Sprintf("UDP 0/%d received", r.UDPSent)
	default:
		big := "1000B missing"
		if r.UDPBigOK {
			big = "1000B OK"
		}
		udpPart = fmt.Sprintf("UDP %d/%d received (%d ms avg, %d ms jitter, %s)",
			r.UDPReceived, r.UDPSent, r.UDPAvgMs, r.UDPJitterMs, big)
	}
	return tcpPart + " · " + udpPart
}

// RunProbe exercises the friend's forwarded tcpAddr (HTTP GET /ping) and
// udpAddr (20-packet burst: 10x64B + 10x1000B) and returns the measured Result.
func RunProbe(ctx context.Context, tcpAddr, udpAddr netip.AddrPort) Result {
	var res Result
	res.TCPOK, res.TCPMs, res.TCPError = probeTCP(ctx, tcpAddr)
	res.UDPSent, res.UDPReceived, res.UDPBigOK, res.UDPAvgMs, res.UDPJitterMs, res.UDPError = probeUDP(ctx, udpAddr)
	return res
}

func probeTCP(ctx context.Context, addr netip.AddrPort) (ok bool, ms int64, errText string) {
	if !addr.IsValid() {
		return false, 0, "invalid TCP address"
	}
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/ping", nil)
	if err != nil {
		return false, 0, err.Error()
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return false, 0, conciseErr(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	elapsed := time.Since(start)
	if err != nil {
		return false, 0, conciseErr(err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != pingBody {
		return false, 0, fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode)
	}
	return true, elapsed.Milliseconds(), ""
}

func probeUDP(ctx context.Context, addr netip.AddrPort) (sent, received int, bigOK bool, avgMs, jitterMs int64, errText string) {
	if !addr.IsValid() {
		return 0, 0, false, 0, 0, "invalid UDP address"
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return 0, 0, false, 0, 0, conciseErr(err)
	}
	defer conn.Close()

	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	wantLen := make([]int, totalBurst)
	sentAt := make([]time.Time, totalBurst)
	for i := range totalBurst {
		if i < smallCount {
			wantLen[i] = smallSize
		} else {
			wantLen[i] = bigSize
		}
	}

	var (
		mu       sync.Mutex
		seen     = make([]bool, totalBurst)
		rtts     []time.Duration
		readErr  string
		doneRecv = make(chan struct{})
	)
	_ = conn.SetReadDeadline(time.Now().Add(time.Duration(totalBurst)*burstGap + waitAfterTx))

	go func() {
		defer close(doneRecv)
		buf := make([]byte, 2048)
		for {
			n, _, rerr := conn.ReadFromUDPAddrPort(buf)
			if rerr != nil {
				mu.Lock()
				if readErr == "" && !errors.Is(rerr, net.ErrClosed) {
					var ne net.Error
					if !errors.As(rerr, &ne) || !ne.Timeout() {
						readErr = conciseErr(rerr)
					}
				}
				mu.Unlock()
				return
			}
			now := time.Now()
			if n < len(udpMagic)+4 || string(buf[:len(udpMagic)]) != udpMagic {
				continue
			}
			seq := int(binary.BigEndian.Uint32(buf[len(udpMagic) : len(udpMagic)+4]))
			if seq < 0 || seq >= totalBurst || n != wantLen[seq] {
				continue
			}
			mu.Lock()
			if !seen[seq] && !sentAt[seq].IsZero() {
				seen[seq] = true
				rtts = append(rtts, now.Sub(sentAt[seq]))
				received++
				if wantLen[seq] == bigSize {
					bigOK = true
				}
				if received == totalBurst {
					mu.Unlock()
					return
				}
			}
			mu.Unlock()
		}
	}()

	var writeErr string
	for i := range totalBurst {
		if ctx.Err() != nil {
			break
		}
		pkt := make([]byte, wantLen[i])
		copy(pkt, udpMagic)
		binary.BigEndian.PutUint32(pkt[len(udpMagic):len(udpMagic)+4], uint32(i))
		for j := len(udpMagic) + 4; j < len(pkt); j++ {
			pkt[j] = byte(j ^ i)
		}

		mu.Lock()
		sentAt[i] = time.Now()
		mu.Unlock()
		sent++
		if _, werr := conn.WriteToUDPAddrPort(pkt, addr); werr != nil && writeErr == "" {
			writeErr = conciseErr(werr)
		}
		if i+1 < totalBurst {
			select {
			case <-ctx.Done():
			case <-time.After(burstGap):
			}
		}
	}

	waitDeadline := time.NewTimer(waitAfterTx)
	defer waitDeadline.Stop()
	select {
	case <-doneRecv:
	case <-waitDeadline.C:
		_ = conn.Close()
		<-doneRecv
	case <-ctx.Done():
		_ = conn.Close()
		<-doneRecv
	}

	mu.Lock()
	defer mu.Unlock()
	if len(rtts) > 0 {
		var total time.Duration
		for _, d := range rtts {
			total += d
		}
		avgMs = (total / time.Duration(len(rtts))).Milliseconds()
		if len(rtts) > 1 {
			var diffSum time.Duration
			for i := 1; i < len(rtts); i++ {
				diff := rtts[i] - rtts[i-1]
				if diff < 0 {
					diff = -diff
				}
				diffSum += diff
			}
			jitterMs = (diffSum / time.Duration(len(rtts)-1)).Milliseconds()
		}
	}
	if received == 0 {
		if writeErr != "" {
			errText = writeErr
		} else if readErr != "" {
			errText = readErr
		} else if ctx.Err() != nil {
			errText = ctx.Err().Error()
		}
	}
	return sent, received, bigOK, avgMs, jitterMs, errText
}

func conciseErr(err error) string {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return strings.TrimSpace(oe.Err.Error())
	}
	return strings.TrimSpace(bytes.NewBufferString(err.Error()).String())
}
