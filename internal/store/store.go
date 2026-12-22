package store

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"jamestown/internal/config"
)

// EndpointResult captures a browser-probed URL reachability check.
type EndpointResult struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Reachable  bool     `json:"reachable"`
	DurationMs *float64 `json:"duration_ms,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// Report is a single completed network test submission stored in JSONL.
type Report struct {
	ID          string `json:"id"`
	Timestamp   string `json:"timestamp"`
	TimeDisplay string `json:"time"`
	Site        string `json:"site"`
	AutoSite    string `json:"auto_site,omitempty"`
	IP          string `json:"ip"`
	ConnType    string `json:"conn_type,omitempty"`
	Note        string `json:"note,omitempty"`
	UserAgent   string `json:"user_agent,omitempty"`
	Status      string `json:"status"` // healthy, degraded, failed

	// Unloaded WebSocket / TCP latency
	LatMedMs *float64 `json:"lat_med,omitempty"`
	LatMinMs *float64 `json:"lat_min,omitempty"`
	LatMaxMs *float64 `json:"lat_max,omitempty"`
	LatP95Ms *float64 `json:"lat_p95,omitempty"`
	JitterMs *float64 `json:"jitter,omitempty"`

	// WebRTC DataChannel (true UDP)
	UDPStatus     string   `json:"udp_status"` // ok, blocked, unsupported, error
	UDPLatMedMs   *float64 `json:"udp_lat_med,omitempty"`
	UDPJitterMs   *float64 `json:"udp_jitter,omitempty"`
	UDPLossPct    *float64 `json:"udp_loss,omitempty"`
	UDPOutOfOrder *int     `json:"udp_ooo,omitempty"`
	UDPSent       *int     `json:"udp_sent,omitempty"`
	UDPReceived   *int     `json:"udp_recv,omitempty"`
	UDPMaxPayload *int     `json:"udp_max_payload,omitempty"`

	// Throughput & Bufferbloat
	SpeedSkipped    bool     `json:"speed_skipped,omitempty"`
	DownMbps        *float64 `json:"down,omitempty"`
	UpMbps          *float64 `json:"up,omitempty"`
	UpClientMbps    *float64 `json:"up_client,omitempty"`
	DownLoadedLatMs *float64 `json:"down_loaded_lat,omitempty"`
	UpLoadedLatMs   *float64 `json:"up_loaded_lat,omitempty"`
	DownBloatMs     *float64 `json:"down_bloat,omitempty"`
	UpBloatMs       *float64 `json:"up_bloat,omitempty"`
	TCPRetransmits  *int     `json:"tcp_retrans,omitempty"`

	// Tunnel / MTU / Path
	TCPMSS        *int   `json:"tcp_mss,omitempty"`
	SocketPMTU    *int   `json:"socket_pmtu,omitempty"`
	PingPMTU      *int   `json:"ping_pmtu,omitempty"`
	ICMPReachable *bool  `json:"icmp_reachable,omitempty"`
	MTUWarning    string `json:"mtu_warning,omitempty"`
	Hops          *int   `json:"hops,omitempty"`
	Trace         string `json:"trace,omitempty"`

	// Split-DNS / third-party endpoint probes
	Endpoints []EndpointResult `json:"endpoints,omitempty"`
	Reasons   []string         `json:"reasons,omitempty"`
}

// SiteSummary groups historical runs for a single site/location.
type SiteSummary struct {
	Site       string   `json:"site"`
	Expected   bool     `json:"expected"`
	CheckedIn  bool     `json:"checked_in"`
	Status     string   `json:"status"` // healthy, degraded, failed, missing
	RunCount   int      `json:"run_count"`
	Latest     *Report  `json:"latest,omitempty"`
	Previous   *Report  `json:"previous,omitempty"`
	History    []Report `json:"history,omitempty"`
}

// Store manages thread-safe JSONL persistence and in-memory querying.
type Store struct {
	mu      sync.RWMutex
	path    string
	reports []Report
}

// New opens or creates a JSONL store at path and loads any existing records.
func New(path string) (*Store, error) {
	s := &Store{path: path}
	if err := os.MkdirAll(filepath.Dir(filepath.Clean(path)), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir data dir: %w", err)
	}
	if err := s.loadExisting(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadExisting() error {
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open store %s: %w", s.path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r Report
		if err := json.Unmarshal(line, &r); err == nil {
			if r.Status == "" {
				r.Status = "healthy"
			}
			s.reports = append(s.reports, r)
		}
	}
	return sc.Err()
}

// NewID generates a compact random hex identifier.
func NewID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Round2 rounds finite floats to 2 decimal places, returning nil for NaN/Inf.
func Round2(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	x := math.Round(*v*100) / 100
	return &x
}

// Grade evaluates a Report against Thresholds and populates Status, MTUWarning, and Reasons.
func Grade(r *Report, th config.Thresholds) {
	r.LatMedMs = Round2(r.LatMedMs)
	r.LatMinMs = Round2(r.LatMinMs)
	r.LatMaxMs = Round2(r.LatMaxMs)
	r.LatP95Ms = Round2(r.LatP95Ms)
	r.JitterMs = Round2(r.JitterMs)
	r.UDPLatMedMs = Round2(r.UDPLatMedMs)
	r.UDPJitterMs = Round2(r.UDPJitterMs)
	r.UDPLossPct = Round2(r.UDPLossPct)
	r.DownMbps = Round2(r.DownMbps)
	r.UpMbps = Round2(r.UpMbps)
	r.UpClientMbps = Round2(r.UpClientMbps)
	r.DownLoadedLatMs = Round2(r.DownLoadedLatMs)
	r.UpLoadedLatMs = Round2(r.UpLoadedLatMs)
	r.DownBloatMs = Round2(r.DownBloatMs)
	r.UpBloatMs = Round2(r.UpBloatMs)

	level := 0 // 0=healthy, 1=degraded, 2=failed
	var reasons []string
	bump := func(lvl int, msg string) {
		if lvl > level {
			level = lvl
		}
		reasons = append(reasons, msg)
	}

	// Latency (prefer UDP median if present, else WS median)
	lat := r.LatMedMs
	if lat == nil {
		lat = r.UDPLatMedMs
	}
	if lat == nil {
		bump(2, "Latency test failed")
	} else if *lat >= th.RTTMs.Fail {
		bump(2, fmt.Sprintf("High latency %.0f ms (>= %.0f ms)", *lat, th.RTTMs.Fail))
	} else if *lat >= th.RTTMs.Warn {
		bump(1, fmt.Sprintf("Elevated latency %.0f ms (>= %.0f ms)", *lat, th.RTTMs.Warn))
	}

	// Jitter
	jit := r.UDPJitterMs
	if jit == nil {
		jit = r.JitterMs
	}
	if jit != nil {
		if *jit >= th.JitterMs.Fail {
			bump(2, fmt.Sprintf("High jitter %.1f ms", *jit))
		} else if *jit >= th.JitterMs.Warn {
			bump(1, fmt.Sprintf("Elevated jitter %.1f ms", *jit))
		}
	}

	// True UDP status & packet loss
	if r.UDPStatus == "blocked" {
		bump(1, "UDP blocked (WebRTC fell back to TCP)")
	}
	if r.UDPLossPct != nil {
		if *r.UDPLossPct >= th.LossPct.Fail {
			bump(2, fmt.Sprintf("Packet loss %.1f%% (>= %.1f%%)", *r.UDPLossPct, th.LossPct.Fail))
		} else if *r.UDPLossPct >= th.LossPct.Warn {
			bump(1, fmt.Sprintf("Packet loss %.1f%% (>= %.1f%%)", *r.UDPLossPct, th.LossPct.Warn))
		}
	}

	// Throughput & bufferbloat
	if !r.SpeedSkipped {
		if r.DownMbps == nil {
			bump(2, "Download test failed")
		} else if *r.DownMbps < th.DownMbps.Fail {
			bump(2, fmt.Sprintf("Low download %.2f Mbps (< %.1f Mbps)", *r.DownMbps, th.DownMbps.Fail))
		} else if *r.DownMbps < th.DownMbps.Warn {
			bump(1, fmt.Sprintf("Slow download %.2f Mbps (< %.1f Mbps)", *r.DownMbps, th.DownMbps.Warn))
		}

		if r.UpMbps == nil {
			bump(2, "Upload test failed")
		} else if *r.UpMbps < th.UpMbps.Fail {
			bump(2, fmt.Sprintf("Low upload %.2f Mbps (< %.1f Mbps)", *r.UpMbps, th.UpMbps.Fail))
		} else if *r.UpMbps < th.UpMbps.Warn {
			bump(1, fmt.Sprintf("Slow upload %.2f Mbps (< %.1f Mbps)", *r.UpMbps, th.UpMbps.Warn))
		}

		maxBloat := 0.0
		if r.DownBloatMs != nil && *r.DownBloatMs > maxBloat {
			maxBloat = *r.DownBloatMs
		}
		if r.UpBloatMs != nil && *r.UpBloatMs > maxBloat {
			maxBloat = *r.UpBloatMs
		}
		if maxBloat >= th.BloatMs.Fail {
			bump(2, fmt.Sprintf("Severe bufferbloat +%.0f ms under load", maxBloat))
		} else if maxBloat >= th.BloatMs.Warn {
			bump(1, fmt.Sprintf("Moderate bufferbloat +%.0f ms under load", maxBloat))
		}
	}

	// MTU / MSS mismatch warning
	if r.UDPMaxPayload != nil && *r.UDPMaxPayload > 0 && *r.UDPMaxPayload < 1360 {
		msg := fmt.Sprintf("UDP payloads > %d B dropped (possible VPN/tunnel MTU blackhole)", *r.UDPMaxPayload)
		r.MTUWarning = msg
		bump(1, msg)
	} else if r.PingPMTU != nil && *r.PingPMTU > 0 && *r.PingPMTU < 1500 && r.TCPMSS != nil && *r.TCPMSS+40 > *r.PingPMTU {
		msg := fmt.Sprintf("TCP MSS (%d -> %d MTU) exceeds reverse Path MTU (%d); check MSS clamping", *r.TCPMSS, *r.TCPMSS+40, *r.PingPMTU)
		r.MTUWarning = msg
		bump(1, msg)
	} else if r.PingPMTU != nil && *r.PingPMTU > 0 && *r.PingPMTU < 1500 {
		r.MTUWarning = fmt.Sprintf("Tunnel/encapsulation detected (Path MTU %d B)", *r.PingPMTU)
	}

	// Endpoint checks
	for _, ep := range r.Endpoints {
		if !ep.Reachable {
			bump(1, fmt.Sprintf("Target %q unreachable (DNS or firewall)", ep.Name))
		}
	}

	switch level {
	case 2:
		r.Status = "failed"
	case 1:
		r.Status = "degraded"
	default:
		r.Status = "healthy"
	}
	r.Reasons = reasons
}

// Append persists a Report to disk as a JSONL line and updates memory state.
func (s *Store) Append(r Report) (Report, error) {
	now := time.Now()
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.Timestamp == "" {
		r.Timestamp = now.UTC().Format(time.RFC3339)
	}
	if r.TimeDisplay == "" {
		r.TimeDisplay = now.Format("2006-01-02 15:04:05")
	}

	line, err := json.Marshal(r)
	if err != nil {
		return r, fmt.Errorf("marshal report: %w", err)
	}
	line = append(line, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return r, fmt.Errorf("open %s: %w", s.path, err)
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return r, fmt.Errorf("write %s: %w", s.path, werr)
	}
	if cerr != nil {
		return r, fmt.Errorf("close %s: %w", s.path, cerr)
	}
	s.reports = append(s.reports, r)
	return r, nil
}

// All returns a chronological copy of every recorded report.
func (s *Store) All() []Report {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Report, len(s.reports))
	copy(out, s.reports)
	return out
}

// Summarize builds the roll-call and per-site historical runs (newest first in History).
func (s *Store) Summarize(expectedSites []string) []SiteSummary {
	all := s.All()
	bySite := make(map[string][]Report)
	var extraOrder []string
	expectedSet := make(map[string]bool, len(expectedSites))
	for _, name := range expectedSites {
		expectedSet[name] = true
	}

	for _, r := range all {
		site := strings.TrimSpace(r.Site)
		if site == "" {
			site = "Unknown"
		}
		if _, seen := bySite[site]; !seen && !expectedSet[site] {
			extraOrder = append(extraOrder, site)
		}
		bySite[site] = append(bySite[site], r)
	}

	order := make([]string, 0, len(expectedSites)+len(extraOrder))
	order = append(order, expectedSites...)
	order = append(order, extraOrder...)

	summaries := make([]SiteSummary, 0, len(order))
	for _, name := range order {
		runs := bySite[name]
		sum := SiteSummary{
			Site:      name,
			Expected:  expectedSet[name],
			CheckedIn: len(runs) > 0,
			Status:    "missing",
			RunCount:  len(runs),
		}
		if len(runs) > 0 {
			hist := make([]Report, len(runs))
			for i := range runs {
				hist[i] = runs[len(runs)-1-i] // newest first
			}
			latest := hist[0]
			sum.Latest = &latest
			sum.Status = latest.Status
			if len(hist) > 1 {
				prev := hist[1]
				sum.Previous = &prev
			}
			sum.History = hist
		}
		summaries = append(summaries, sum)
	}
	return summaries
}

// ExportCSV serializes all reports into CSV bytes.
func (s *Store) ExportCSV() ([]byte, error) {
	all := s.All()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	cols := []string{
		"id", "timestamp", "time", "site", "auto_site", "ip", "conn_type", "status",
		"lat_med", "lat_min", "lat_max", "lat_p95", "jitter",
		"udp_status", "udp_lat_med", "udp_jitter", "udp_loss", "udp_ooo", "udp_max_payload",
		"down", "up", "down_bloat", "up_bloat", "tcp_retrans",
		"tcp_mss", "ping_pmtu", "hops", "mtu_warning", "reasons", "note",
	}
	if err := w.Write(cols); err != nil {
		return nil, err
	}
	fmtFloat := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', 2, 64)
	}
	fmtInt := func(p *int) string {
		if p == nil {
			return ""
		}
		return strconv.Itoa(*p)
	}
	for _, r := range all {
		row := []string{
			r.ID, r.Timestamp, r.TimeDisplay, r.Site, r.AutoSite, r.IP, r.ConnType, r.Status,
			fmtFloat(r.LatMedMs), fmtFloat(r.LatMinMs), fmtFloat(r.LatMaxMs), fmtFloat(r.LatP95Ms), fmtFloat(r.JitterMs),
			r.UDPStatus, fmtFloat(r.UDPLatMedMs), fmtFloat(r.UDPJitterMs), fmtFloat(r.UDPLossPct), fmtInt(r.UDPOutOfOrder), fmtInt(r.UDPMaxPayload),
			fmtFloat(r.DownMbps), fmtFloat(r.UpMbps), fmtFloat(r.DownBloatMs), fmtFloat(r.UpBloatMs), fmtInt(r.TCPRetransmits),
			fmtInt(r.TCPMSS), fmtInt(r.PingPMTU), fmtInt(r.Hops), r.MTUWarning, strings.Join(r.Reasons, "; "), r.Note,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}
