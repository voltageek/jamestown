package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"jamestown/internal/config"
	"jamestown/internal/diag"
	"jamestown/internal/queue"
	"jamestown/internal/rtc"
	"jamestown/internal/server/web"
	"jamestown/internal/store"
	"jamestown/internal/tcpinfo"
)

// Options configures optional server runtime flags.
type Options struct {
	TrustProxy bool
}

type speedStats struct {
	mu            sync.Mutex
	createdAt     time.Time
	tcpMSS        int
	socketPMTU    int
	retransDelta  int
	hasRetrans    bool
	firstByteAt   time.Time
	lastByteAt    time.Time
	warmupCutoff  time.Time
	steadyStartAt time.Time
	totalBytes    int64
	steadyBytes   int64
}

func (st *speedStats) recordDownloadSocket(before, after tcpinfo.Stats) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if after.Supported {
		if after.MSS > 0 {
			st.tcpMSS = after.MSS
		}
		if after.PMTU > 0 {
			st.socketPMTU = after.PMTU
		}
		if before.Supported && after.TotalRetrans >= before.TotalRetrans {
			st.retransDelta += after.TotalRetrans - before.TotalRetrans
			st.hasRetrans = true
		}
	}
}

func (st *speedStats) recordUploadChunk(n int, now time.Time) {
	if n <= 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.firstByteAt.IsZero() {
		st.firstByteAt = now
		st.warmupCutoff = now.Add(500 * time.Millisecond)
	}
	st.lastByteAt = now
	st.totalBytes += int64(n)
	if now.After(st.warmupCutoff) {
		if st.steadyStartAt.IsZero() {
			st.steadyStartAt = st.warmupCutoff
		}
		st.steadyBytes += int64(n)
	}
}

// SpeedStatsSnapshot is the server-verified throughput and TCP health summary for a token.
type SpeedStatsSnapshot struct {
	UpMbps         *float64 `json:"up_mbps,omitempty"`
	UpBytes        int64    `json:"up_bytes"`
	TCPRetransmits *int     `json:"tcp_retrans,omitempty"`
	TCPMSS         *int     `json:"tcp_mss,omitempty"`
	SocketPMTU     *int     `json:"socket_pmtu,omitempty"`
}

func (st *speedStats) snapshot() SpeedStatsSnapshot {
	st.mu.Lock()
	defer st.mu.Unlock()

	var out SpeedStatsSnapshot
	out.UpBytes = st.totalBytes
	if st.tcpMSS > 0 {
		v := st.tcpMSS
		out.TCPMSS = &v
	}
	if st.socketPMTU > 0 {
		v := st.socketPMTU
		out.SocketPMTU = &v
	}
	if st.hasRetrans {
		v := st.retransDelta
		out.TCPRetransmits = &v
	}

	if !st.firstByteAt.IsZero() && st.totalBytes > 0 {
		if !st.steadyStartAt.IsZero() && st.steadyBytes > 0 && st.lastByteAt.Sub(st.steadyStartAt) >= 1200*time.Millisecond {
			sec := st.lastByteAt.Sub(st.steadyStartAt).Seconds()
			mbps := float64(st.steadyBytes*8) / sec / 1e6
			out.UpMbps = store.Round2(&mbps)
		} else if dur := st.lastByteAt.Sub(st.firstByteAt); dur >= 5*time.Millisecond {
			mbps := float64(st.totalBytes*8) / dur.Seconds() / 1e6
			out.UpMbps = store.Round2(&mbps)
		}
	}
	return out
}

// Server wires HTTP, WebSocket, WebRTC ICE-Lite UDP, speed test scheduler, and SSE dashboard together.
type Server struct {
	cfg        *config.Config
	opts       Options
	store      *store.Store
	diag       *diag.Pool
	rtc        *rtc.Service
	hub        *Hub
	sched      *queue.Scheduler
	httpServer *http.Server

	statsMu     sync.Mutex
	tokenStats  map[string]*speedStats
	httpLeases  map[string]*queue.Lease
	chunkSeq    atomic.Uint64
}

// New constructs a Jamestown Server bound to the configured TCP & UDP port.
func New(cfg *config.Config, st *store.Store, opts Options) (*Server, net.Listener, error) {
	tcpLn, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, nil, fmt.Errorf("listen tcp %s: %w", cfg.Listen, err)
	}

	tcpAddr := tcpLn.Addr().(*net.TCPAddr)
	listenHost, _, _ := net.SplitHostPort(cfg.Listen)

	rtcSvc, err := rtc.NewService(listenHost, tcpAddr.Port)
	if err != nil {
		_ = tcpLn.Close()
		return nil, nil, fmt.Errorf("start webrtc udp on port %d: %w", tcpAddr.Port, err)
	}

	hub := NewHub()
	s := &Server{
		cfg:        cfg,
		opts:       opts,
		store:      st,
		diag:       diag.NewPool(cfg.TraceWorkers),
		rtc:        rtcSvc,
		hub:        hub,
		tokenStats: make(map[string]*speedStats),
		httpLeases: make(map[string]*queue.Lease),
	}

	estPerRun := cfg.SpeedDurationSec*2 + 2
	maxLease := time.Duration(cfg.SpeedDurationSec*4+20) * time.Second
	s.sched = queue.New(estPerRun, maxLease, func(snap queue.Snapshot) {
		hub.Broadcast("queue", snap)
	})

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	s.httpServer = &http.Server{
		Handler:     mux,
		ConnContext: tcpinfo.SaveConnInContext,
	}
	return s, tcpLn, nil
}

// Serve accepts incoming HTTP/WebSocket connections on tcpLn until Shutdown.
func (s *Server) Serve(tcpLn net.Listener) error {
	return s.httpServer.Serve(tcpLn)
}

// Shutdown gracefully closes HTTP, WebSocket, and WebRTC UDP resources.
func (s *Server) Shutdown(ctx context.Context) error {
	err1 := s.httpServer.Shutdown(ctx)
	err2 := s.rtc.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/results", s.handleDashboardPage)
	mux.HandleFunc("/results.csv", s.handleCSV)
	mux.HandleFunc("/results.json", s.handleResultsJSON)
	mux.Handle("/static/", http.StripPrefix("/static/", http.HandlerFunc(s.handleStatic)))

	mux.HandleFunc("/api/bootstrap", s.handleBootstrap)
	mux.HandleFunc("/api/ping", s.handlePing)
	mux.HandleFunc("/api/ws", s.handleWS)
	mux.HandleFunc("/api/webrtc/offer", s.handleWebRTCOffer)
	mux.HandleFunc("/api/download", s.handleDownload)
	mux.HandleFunc("/api/upload", s.handleUpload)
	mux.HandleFunc("/api/speed/acquire", s.handleHTTPAcquireSpeed)
	mux.HandleFunc("/api/speed/release", s.handleHTTPReleaseSpeed)
	mux.HandleFunc("/api/speed/stats", s.handleSpeedStats)
	mux.HandleFunc("/api/trace", s.handleHTTPTrace)
	mux.HandleFunc("/api/report", s.handleReport)
	mux.HandleFunc("/api/state", s.handleState)
	mux.Handle("/api/events", s.hub)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	serveEmbeddedFile(w, "index.html", "text/html; charset=utf-8")
}

func (s *Server) handleDashboardPage(w http.ResponseWriter, r *http.Request) {
	serveEmbeddedFile(w, "dashboard.html", "text/html; charset=utf-8")
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	var ctype string
	switch name {
	case "style.css":
		ctype = "text/css; charset=utf-8"
	case "app.js", "dashboard.js":
		ctype = "application/javascript; charset=utf-8"
	case "logo-mark.png", "logo-transparent.png", "favicon.png":
		ctype = "image/png"
	default:
		http.NotFound(w, r)
		return
	}
	serveEmbeddedFile(w, name, ctype)
}

func serveEmbeddedFile(w http.ResponseWriter, name, ctype string) {
	data, err := fs.ReadFile(web.Assets, name)
	if err != nil {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "json encode error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

func (s *Server) clientIP(r *http.Request) string {
	if s.opts.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if addr, err := netip.ParseAddr(first); err == nil {
				return addr.Unmap().String()
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, err := netip.ParseAddr(xri); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

func detectClientOSHint(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "windows"):
		return "windows"
	case strings.Contains(l, "mac os") || strings.Contains(l, "macintosh"):
		return "macos"
	case strings.Contains(l, "android") || strings.Contains(l, "iphone") || strings.Contains(l, "ipad"):
		return "mobile"
	case strings.Contains(l, "linux"):
		return "linux"
	default:
		return "unknown"
	}
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	autoSite := s.cfg.SiteOf(ip)
	tStats := tcpinfo.InspectRequest(r)

	hostOnly := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil && h != "" {
		hostOnly = h
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ip":                 ip,
		"auto_site":          autoSite,
		"host":               r.Host,
		"host_only":          hostOnly,
		"client_os_hint":     detectClientOSHint(r.UserAgent()),
		"title":              s.cfg.Title,
		"server_name":        s.cfg.ServerName,
		"is_rollcall":        s.cfg.IsRollCall(),
		"sites":              s.cfg.SiteNames(),
		"targets":            s.cfg.Targets,
		"thresholds":         s.cfg.Thresholds,
		"speed_duration_sec": s.cfg.SpeedDurationSec,
		"tcp_info":           tStats,
	})
}

func (s *Server) handlePing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleWebRTCOffer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SDP string `json:"sdp"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil || strings.TrimSpace(req.SDP) == "" {
		http.Error(w, "invalid sdp offer", http.StatusBadRequest)
		return
	}
	answerSDP, err := s.rtc.AcceptOffer(req.SDP)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answerSDP = s.injectHostHeaderCandidate(r, answerSDP)
	writeJSON(w, http.StatusOK, map[string]string{"sdp": answerSDP})
}

// injectHostHeaderCandidate ensures 1:1 NAT / Docker port-forwarded setups work seamlessly
// when the client accessed the server via an external IP literal not bound locally inside the container.
func (s *Server) injectHostHeaderCandidate(r *http.Request, sdp string) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return sdp
	}
	ipStr := addr.Unmap().String()
	if strings.Contains(sdp, " "+ipStr+" ") {
		return sdp
	}
	extra := fmt.Sprintf("a=candidate:9999 1 udp 2130706431 %s %d typ host\r\n", ipStr, s.rtc.Port())
	if idx := strings.Index(sdp, "a=candidate:"); idx >= 0 {
		return sdp[:idx] + extra + sdp[idx:]
	}
	return sdp + extra
}

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	CheckOrigin:     func(_ *http.Request) bool { return true },
}

type wsEnvelope struct {
	Type string  `json:"type"`
	Seq  int     `json:"seq,omitempty"`
	T    float64 `json:"t,omitempty"`
	Site string  `json:"site,omitempty"`
	Stage string `json:"stage,omitempty"`
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	initialTCP := tcpinfo.InspectRequest(r)
	ip := s.clientIP(r)
	autoSite := s.cfg.SiteOf(ip)

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	sessionID := store.NewID()
	ctx, cancel := context.WithCancel(r.Context())
	var writeMu sync.Mutex
	send := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(v)
	}

	var leaseMu sync.Mutex
	var activeLease *queue.Lease
	releaseLease := func() {
		leaseMu.Lock()
		l := activeLease
		activeLease = nil
		leaseMu.Unlock()
		if l != nil {
			l.Release()
		}
	}

	defer func() {
		cancel()
		releaseLease()
		s.hub.RemoveSession(sessionID)
		_ = conn.Close()
	}()

	currentSite := autoSite
	if currentSite == "" {
		currentSite = ip
	}
	_ = send(map[string]any{
		"type":       "hello",
		"session_id": sessionID,
		"ip":         ip,
		"auto_site":  autoSite,
		"tcp_info":   initialTCP,
	})

	var diagStarted atomic.Bool

	for {
		var msg wsEnvelope
		if err := conn.ReadJSON(&msg); err != nil {
			return
		}
		switch msg.Type {
		case "ping":
			_ = send(map[string]any{
				"type": "pong",
				"seq":  msg.Seq,
				"t":    msg.T,
			})

		case "set_meta":
			if strings.TrimSpace(msg.Site) != "" {
				currentSite = strings.TrimSpace(msg.Site)
			}
			if msg.Stage != "" {
				s.hub.UpdateSession(sessionID, currentSite, ip, msg.Stage)
			}

		case "start_diag":
			if diagStarted.CompareAndSwap(false, true) {
				// Run DF-ping Path MTU probe concurrently
				go func() {
					res := s.diag.ProbeMTU(ctx, ip)
					payload := map[string]any{
						"type":           "mtu_result",
						"icmp_reachable": res.ICMPReachable,
						"path_mtu":       res.PathMTU,
					}
					if initialTCP.Supported {
						payload["tcp_mss"] = initialTCP.MSS
						payload["socket_pmtu"] = initialTCP.PMTU
					}
					_ = send(payload)
				}()

				// Run streaming reverse traceroute concurrently
				go func() {
					res, err := s.diag.RunTrace(ctx, ip, func(line string) {
						_ = send(map[string]any{
							"type": "trace_line",
							"line": line,
						})
					})
					if err != nil {
						return
					}
					_ = send(map[string]any{
						"type":   "trace_done",
						"output": res.Output,
						"hops":   res.Hops,
						"tool":   res.Tool,
					})
				}()
			}

		case "acquire_speed":
			if strings.TrimSpace(msg.Site) != "" {
				currentSite = strings.TrimSpace(msg.Site)
			}
			go func(siteName string) {
				leaseMu.Lock()
				already := activeLease != nil
				leaseMu.Unlock()
				if already {
					return
				}
				lease, err := s.sched.Acquire(ctx, sessionID, siteName, ip, func(pos, eta int) {
					s.hub.UpdateSession(sessionID, siteName, ip, fmt.Sprintf("queued (#%d)", pos))
					_ = send(map[string]any{
						"type":     "speed_queued",
						"position": pos,
						"eta_sec":  eta,
					})
				})
				if err != nil {
					return
				}
				leaseMu.Lock()
				if ctx.Err() != nil {
					leaseMu.Unlock()
					lease.Release()
					return
				}
				activeLease = lease
				leaseMu.Unlock()

				s.ensureTokenStats(lease.Token, initialTCP)
				s.hub.UpdateSession(sessionID, siteName, ip, "speed test")
				_ = send(map[string]any{
					"type":         "speed_ready",
					"token":        lease.Token,
					"duration_sec": s.cfg.SpeedDurationSec,
				})
			}(currentSite)

		case "release_speed":
			releaseLease()
		}
	}
}

func (s *Server) ensureTokenStats(token string, initial tcpinfo.Stats) *speedStats {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()

	// Opportunistically prune old token stats (> 5 minutes)
	cutoff := time.Now().Add(-5 * time.Minute)
	for k, v := range s.tokenStats {
		if v.createdAt.Before(cutoff) {
			delete(s.tokenStats, k)
		}
	}

	st, ok := s.tokenStats[token]
	if !ok {
		st = &speedStats{
			createdAt:  time.Now(),
			tcpMSS:     initial.MSS,
			socketPMTU: initial.PMTU,
		}
		s.tokenStats[token] = st
	}
	return st
}

func (s *Server) getTokenStats(token string) *speedStats {
	if token == "" {
		return nil
	}
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	return s.tokenStats[token]
}

// HTTP fallback for acquiring a speed slot if WebSockets are blocked by an intermediary proxy.
func (s *Server) handleHTTPAcquireSpeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Site string `json:"site"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	ip := s.clientIP(r)
	site := strings.TrimSpace(req.Site)
	if site == "" {
		site = s.cfg.SiteOf(ip)
	}
	if site == "" {
		site = ip
	}
	lease, err := s.sched.Acquire(r.Context(), store.NewID(), site, ip, nil)
	if err != nil {
		http.Error(w, "canceled", http.StatusRequestTimeout)
		return
	}
	s.ensureTokenStats(lease.Token, tcpinfo.InspectRequest(r))
	s.statsMu.Lock()
	s.httpLeases[lease.Token] = lease
	s.statsMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"token":        lease.Token,
		"duration_sec": s.cfg.SpeedDurationSec,
	})
}

func (s *Server) handleHTTPReleaseSpeed(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	s.statsMu.Lock()
	l := s.httpLeases[token]
	delete(s.httpLeases, token)
	s.statsMu.Unlock()
	if l != nil {
		l.Release()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"released": true})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token != "" {
		s.sched.SetPhase(token, "download")
	}

	beforeTCP := tcpinfo.InspectRequest(r)
	st := s.ensureTokenStats(token, beforeTCP)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	idx := int(s.chunkSeq.Add(1) * 7)

	// Prefer fixed-size Content-Length chunks so buffering AV scanners / HTTP proxies release data immediately.
	if qBytes := r.URL.Query().Get("bytes"); qBytes != "" {
		total, err := strconv.Atoi(qBytes)
		if err != nil || total < 64*1024 {
			total = 64 * 1024
		}
		if total > 16*1024*1024 {
			total = 16 * 1024 * 1024
		}
		w.Header().Set("Content-Length", strconv.Itoa(total))
		w.WriteHeader(http.StatusOK)

		left := total
		for left > 0 {
			if r.Context().Err() != nil {
				break
			}
			chunk := randomSlice(idx)
			if len(chunk) > left {
				chunk = chunk[:left]
			}
			if _, err := w.Write(chunk); err != nil {
				break
			}
			left -= len(chunk)
			idx++
		}

		afterTCP := tcpinfo.InspectRequest(r)
		if st != nil {
			st.recordDownloadSocket(beforeTCP, afterTCP)
		}
		return
	}

	// Legacy time-streamed fallback when ?bytes is omitted
	sec := s.cfg.SpeedDurationSec
	if qSec, err := strconv.Atoi(r.URL.Query().Get("sec")); err == nil && qSec >= 1 && qSec <= 30 {
		sec = qSec
	}

	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	deadline := time.Now().Add(time.Duration(sec)*time.Second + 750*time.Millisecond)

	for time.Now().Before(deadline) {
		if r.Context().Err() != nil {
			break
		}
		if _, err := w.Write(randomSlice(idx)); err != nil {
			break
		}
		idx++
		if flusher != nil && idx%4 == 0 {
			flusher.Flush()
		}
	}

	afterTCP := tcpinfo.InspectRequest(r)
	if st != nil {
		st.recordDownloadSocket(beforeTCP, afterTCP)
	}
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := r.URL.Query().Get("token")
	if token != "" {
		s.sched.SetPhase(token, "upload")
	}
	st := s.ensureTokenStats(token, tcpinfo.InspectRequest(r))

	buf := make([]byte, 32*1024)
	var received int64
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			received += int64(n)
			if st != nil {
				st.recordUploadChunk(n, time.Now())
			}
		}
		if err != nil {
			break
		}
	}

	var snap SpeedStatsSnapshot
	if st != nil {
		snap = st.snapshot()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"chunk_bytes": received,
		"stats":       snap,
	})
}

func (s *Server) handleSpeedStats(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	var snap SpeedStatsSnapshot
	if st := s.getTokenStats(token); st != nil {
		snap = st.snapshot()
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleHTTPTrace(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	res, err := s.diag.RunTrace(r.Context(), ip, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestTimeout)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type reportSubmission struct {
	Token string `json:"token,omitempty"`
	store.Report
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var sub reportSubmission
	if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&sub); err != nil {
		http.Error(w, "invalid json report", http.StatusBadRequest)
		return
	}

	rep := sub.Report
	ip := s.clientIP(r)
	autoSite := s.cfg.SiteOf(ip)

	rep.ID = ""
	rep.Timestamp = ""
	rep.TimeDisplay = ""
	rep.IP = ip
	rep.AutoSite = autoSite
	rep.UserAgent = truncateStr(r.UserAgent(), 180)
	rep.Site = truncateStr(strings.TrimSpace(rep.Site), 64)
	if rep.Site == "" {
		if autoSite != "" {
			rep.Site = autoSite
		} else {
			rep.Site = ip
		}
	}
	rep.ConnType = truncateStr(strings.TrimSpace(rep.ConnType), 24)
	rep.Note = truncateStr(strings.TrimSpace(rep.Note), 240)
	rep.Trace = truncateStr(rep.Trace, 16384)

	// Merge server-verified upload throughput and kernel TCP_INFO stats when available
	if st := s.getTokenStats(sub.Token); st != nil {
		snap := st.snapshot()
		if snap.UpMbps != nil {
			rep.UpClientMbps = rep.UpMbps
			rep.UpMbps = snap.UpMbps
		}
		if snap.TCPRetransmits != nil {
			rep.TCPRetransmits = snap.TCPRetransmits
		}
		if rep.TCPMSS == nil && snap.TCPMSS != nil {
			rep.TCPMSS = snap.TCPMSS
		}
		if rep.SocketPMTU == nil && snap.SocketPMTU != nil {
			rep.SocketPMTU = snap.SocketPMTU
		}
	} else {
		tInfo := tcpinfo.InspectRequest(r)
		if tInfo.Supported {
			if rep.TCPMSS == nil && tInfo.MSS > 0 {
				v := tInfo.MSS
				rep.TCPMSS = &v
			}
			if rep.SocketPMTU == nil && tInfo.PMTU > 0 {
				v := tInfo.PMTU
				rep.SocketPMTU = &v
			}
		}
	}

	// Compute bufferbloat deltas from baseline WS latency if loaded latencies were measured
	if rep.LatMedMs != nil {
		if rep.DownLoadedLatMs != nil && rep.DownBloatMs == nil {
			d := *rep.DownLoadedLatMs - *rep.LatMedMs
			if d < 0 {
				d = 0
			}
			rep.DownBloatMs = &d
		}
		if rep.UpLoadedLatMs != nil && rep.UpBloatMs == nil {
			d := *rep.UpLoadedLatMs - *rep.LatMedMs
			if d < 0 {
				d = 0
			}
			rep.UpBloatMs = &d
		}
	}

	store.Grade(&rep, s.cfg.ThresholdsFor(rep.Site))

	saved, err := s.store.Append(rep)
	if err != nil {
		http.Error(w, "failed to save report", http.StatusInternalServerError)
		return
	}

	s.hub.Broadcast("report", map[string]any{
		"report":    saved,
		"summaries": s.store.Summarize(s.cfg.SiteNames()),
	})

	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"title":           s.cfg.Title,
		"server_name":     s.cfg.ServerName,
		"is_rollcall":     s.cfg.IsRollCall(),
		"expected_count":  len(s.cfg.Sites),
		"thresholds":      s.cfg.Thresholds,
		"summaries":       s.store.Summarize(s.cfg.SiteNames()),
		"active_sessions": s.hub.Sessions(),
		"queue":           s.sched.Snapshot(),
	})
}

func (s *Server) handleCSV(w http.ResponseWriter, _ *http.Request) {
	data, err := s.store.ExportCSV()
	if err != nil {
		http.Error(w, "csv export failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="jamestown-results.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleResultsJSON(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="jamestown-results.json"`)
	writeJSON(w, http.StatusOK, s.store.All())
}

func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
