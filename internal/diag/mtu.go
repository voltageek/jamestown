package diag

import (
	"context"
	"net/netip"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// MTUResult summarizes an unprivileged DF-bit ICMP Path MTU probe back to a client.
type MTUResult struct {
	ICMPReachable bool `json:"icmp_reachable"`
	PathMTU       int  `json:"path_mtu,omitempty"`
}

// ProbeMTU discovers reverse Path MTU using unprivileged OS ping with the Don't-Fragment flag.
func (p *Pool) ProbeMTU(ctx context.Context, clientIP string) MTUResult {
	addr, err := netip.ParseAddr(strings.TrimSpace(clientIP))
	if err != nil {
		return MTUResult{}
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return MTUResult{ICMPReachable: true}
	}
	if addr.Is6() {
		// IPv6 minimum MTU is 1280; skip IPv4 DF-flag specific probe
		ok := pingOnce(ctx, addr.String(), 56, false, true)
		if ok {
			return MTUResult{ICMPReachable: true, PathMTU: 1500}
		}
		return MTUResult{ICMPReachable: false}
	}

	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-ctx.Done():
		return MTUResult{}
	}

	ipStr := addr.String()
	// Step 1: Fast small ping to check if client responds to ICMP at all (many Windows clients block ICMP).
	if !pingOnce(ctx, ipStr, 56, false, false) {
		return MTUResult{ICMPReachable: false}
	}

	// Step 2: Fast-path test for standard 1500 MTU (1472 payload + 20 IPv4 + 8 ICMP = 1500).
	const ipICMPHeader = 28
	if pingOnce(ctx, ipStr, 1500-ipICMPHeader, true, false) {
		return MTUResult{ICMPReachable: true, PathMTU: 1500}
	}

	// Step 3: Check common tunnel/PPPoE boundaries & binary search [1280..1496]
	low, high := 1280, 1496
	best := 0
	// Verify lower bound 1280 works with DF
	if pingOnce(ctx, ipStr, low-ipICMPHeader, true, false) {
		best = low
		for high-low > 4 {
			mid := ((low + high) / 2) &^ 3 // align to 4 bytes
			if mid <= low {
				mid = low + 4
			}
			if pingOnce(ctx, ipStr, mid-ipICMPHeader, true, false) {
				best = mid
				low = mid
			} else {
				high = mid - 1
			}
		}
		// Check exact common values right above best (e.g. 1492 PPPoE, 1420 WireGuard, 1400 IPsec)
		for _, candidate := range []int{1380, 1400, 1420, 1440, 1460, 1492} {
			if candidate > best && candidate <= high+4 {
				if pingOnce(ctx, ipStr, candidate-ipICMPHeader, true, false) {
					best = candidate
				}
			}
		}
	}
	return MTUResult{ICMPReachable: true, PathMTU: best}
}

func pingOnce(parent context.Context, ip string, payloadBytes int, dontFragment bool, isIPv6 bool) bool {
	if parent.Err() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 1300*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		args := []string{"-n", "1", "-w", "1000", "-l", strconv.Itoa(payloadBytes)}
		if dontFragment && !isIPv6 {
			args = append(args, "-f")
		}
		args = append(args, ip)
		cmd = exec.CommandContext(ctx, "ping", args...)
	} else {
		args := []string{"-n", "-c", "1", "-W", "1", "-s", strconv.Itoa(payloadBytes)}
		if isIPv6 {
			args = append([]string{"-6"}, args...)
		} else if dontFragment {
			args = append(args, "-M", "do")
		}
		args = append(args, ip)
		cmd = exec.CommandContext(ctx, "ping", args...)
	}

	outBytes, err := cmd.CombinedOutput()
	out := strings.ToUpper(string(outBytes))
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		// Windows ping.exe can return exit 0 on router "Destination host unreachable" or DF messages.
		if strings.Contains(out, "FRAGMENTED") || strings.Contains(out, "UNREACHABLE") || strings.Contains(out, "TIMED OUT") {
			return false
		}
		return strings.Contains(out, "TTL=") || strings.Contains(out, "TIME=") || strings.Contains(out, "TIME<")
	}
	return true
}
