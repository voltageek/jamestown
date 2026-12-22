package diag

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var hopLineRe = regexp.MustCompile(`^\s*(\d+)[:\s]`)

// TraceResult summarizes a reverse traceroute run.
type TraceResult struct {
	Output string `json:"output"`
	Hops   int    `json:"hops"`
	Tool   string `json:"tool"`
}

// Pool bounds concurrent diagnostic subprocesses (traceroute & DF-ping) across sessions.
type Pool struct {
	sem      chan struct{}
	mu       sync.Mutex
	activeIP map[string]int
}

// NewPool creates a bounded diagnostic worker pool.
func NewPool(workers int) *Pool {
	if workers < 1 {
		workers = 1
	}
	return &Pool{
		sem:      make(chan struct{}, workers),
		activeIP: make(map[string]int),
	}
}

// RunTrace executes a reverse traceroute back to clientIP, streaming each output line to onLine.
func (p *Pool) RunTrace(ctx context.Context, clientIP string, onLine func(string)) (TraceResult, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(clientIP))
	if err != nil {
		return TraceResult{}, fmt.Errorf("invalid IP %q", clientIP)
	}
	addr = addr.Unmap()
	ipStr := addr.String()

	// Prevent a single client IP from consuming multiple simultaneous trace workers.
	p.mu.Lock()
	if p.activeIP[ipStr] >= 2 {
		p.mu.Unlock()
		return TraceResult{Output: "A trace to this IP is already running."}, nil
	}
	p.activeIP[ipStr]++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.activeIP[ipStr]--
		if p.activeIP[ipStr] <= 0 {
			delete(p.activeIP, ipStr)
		}
		p.mu.Unlock()
	}()

	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-ctx.Done():
		return TraceResult{}, ctx.Err()
	}

	traceCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()

	tool, args, err := pickTraceCommand(ipStr, addr.Is6())
	if err != nil {
		return TraceResult{Output: err.Error()}, nil
	}

	cmd := exec.CommandContext(traceCtx, tool, args...)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return TraceResult{Output: fmt.Sprintf("Failed to start %s: %v", tool, err), Tool: tool}, nil
	}

	var lines []string
	seenHops := make(map[int]bool)
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			line := sc.Text()
			lines = append(lines, line)
			if hops := parseHopIndex(line); hops > 0 {
				seenHops[hops] = true
			}
			if onLine != nil {
				onLine(line)
			}
		}
	}()

	waitErr := cmd.Wait()
	_ = pw.Close()
	<-scanDone

	out := strings.TrimSpace(strings.Join(lines, "\n"))
	if out == "" {
		if traceCtx.Err() == context.DeadlineExceeded {
			out = "Trace timed out."
		} else if waitErr != nil {
			out = fmt.Sprintf("Trace exited: %v", waitErr)
		} else {
			out = "No output."
		}
	}
	return TraceResult{
		Output: out,
		Hops:   len(seenHops),
		Tool:   tool,
	}, nil
}

func pickTraceCommand(ip string, isIPv6 bool) (string, []string, error) {
	if runtime.GOOS == "windows" {
		path, err := exec.LookPath("tracert")
		if err != nil {
			return "", nil, fmt.Errorf("tracert not found on Windows server")
		}
		return path, []string{"-d", "-h", "20", "-w", "1000", ip}, nil
	}

	if path, err := exec.LookPath("traceroute"); err == nil {
		args := []string{"-n", "-m", "20", "-w", "1", "-q", "2"}
		if isIPv6 {
			args = append([]string{"-6"}, args...)
		}
		args = append(args, ip)
		return path, args, nil
	}
	if path, err := exec.LookPath("tracepath"); err == nil {
		args := []string{"-n", "-m", "20", ip}
		return path, args, nil
	}
	return "", nil, fmt.Errorf("neither 'traceroute' nor 'tracepath' is installed on the server")
}

func parseHopIndex(line string) int {
	// Skip tracepath header/summary lines like " 1?: [LOCALHOST]" or "     Resume: pmtu 1500"
	if strings.Contains(line, "?:") || strings.Contains(line, "Resume:") {
		return 0
	}
	m := hopLineRe.FindStringSubmatch(line)
	if len(m) < 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > 64 {
		return 0
	}
	return n
}
