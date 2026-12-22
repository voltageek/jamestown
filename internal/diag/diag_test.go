package diag

import (
	"context"
	"testing"
)

func TestParseHopIndexAndLoopbackMTU(t *testing.T) {
	cases := []struct {
		line string
		want int
	}{
		{" 1  172.21.11.1  0.412 ms  0.388 ms", 1},
		{"  4    18 ms    19 ms    18 ms  10.0.0.1", 4},
		{" 2:  192.168.1.1                                          0.654ms", 2},
		{" 1?: [LOCALHOST]                      pmtu 1500", 0},
		{"     Resume: pmtu 1500 hops 3 back 3", 0},
		{"traceroute to 172.21.5.10 (172.21.5.10), 20 hops max", 0},
	}
	for _, tc := range cases {
		if got := parseHopIndex(tc.line); got != tc.want {
			t.Errorf("parseHopIndex(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}

	pool := NewPool(2)
	res := pool.ProbeMTU(context.Background(), "127.0.0.1")
	if !res.ICMPReachable || res.PathMTU != 0 {
		t.Fatalf("expected loopback ICMPReachable with unset external PathMTU, got %+v", res)
	}
}
