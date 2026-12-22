package store

import (
	"path/filepath"
	"strings"
	"testing"

	"jamestown/internal/config"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

func TestStorePersistSummarizeAndGrade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "results.jsonl")

	st, err := New(path)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}

	th := config.DefaultThresholds()
	r1 := Report{
		Site:        "Asokwa",
		IP:          "172.21.40.15",
		ConnType:    "ethernet",
		LatMedMs:    fptr(42.3),
		UDPStatus:   "ok",
		UDPLossPct:  fptr(0),
		UDPJitterMs: fptr(4.1),
		DownMbps:    fptr(18.5),
		UpMbps:      fptr(8.2),
		DownBloatMs: fptr(25),
		UpBloatMs:   fptr(35),
	}
	Grade(&r1, th)
	if r1.Status != "healthy" {
		t.Fatalf("expected healthy, got %s (%v)", r1.Status, r1.Reasons)
	}
	if _, err := st.Append(r1); err != nil {
		t.Fatalf("Append r1: %v", err)
	}

	r2 := Report{
		Site:          "Asokwa",
		IP:            "172.21.40.15",
		ConnType:      "wifi",
		LatMedMs:      fptr(55),
		UDPStatus:     "blocked",
		DownMbps:      fptr(12),
		UpMbps:        fptr(3),
		UpBloatMs:     fptr(180),
		TCPMSS:        iptr(1460),
		PingPMTU:      iptr(1400),
		UDPMaxPayload: iptr(1400),
	}
	Grade(&r2, th)
	if r2.Status != "degraded" {
		t.Fatalf("expected degraded, got %s (%v)", r2.Status, r2.Reasons)
	}
	if r2.MTUWarning == "" {
		t.Fatalf("expected MTUWarning when MSS+40 > PingPMTU")
	}
	if _, err := st.Append(r2); err != nil {
		t.Fatalf("Append r2: %v", err)
	}

	// Reload from disk
	st2, err := New(path)
	if err != nil {
		t.Fatalf("Reload store: %v", err)
	}
	sums := st2.Summarize([]string{"Kokomlemle (HQ)", "Asokwa"})
	if len(sums) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(sums))
	}
	if sums[0].CheckedIn || sums[0].Status != "missing" {
		t.Fatalf("expected HQ missing, got %+v", sums[0])
	}
	if !sums[1].CheckedIn || sums[1].RunCount != 2 || sums[1].Previous == nil {
		t.Fatalf("expected Asokwa 2 runs with Previous, got %+v", sums[1])
	}

	csvBytes, err := st2.ExportCSV()
	if err != nil || !strings.Contains(string(csvBytes), "Asokwa") {
		t.Fatalf("ExportCSV failed: %v / %s", err, string(csvBytes))
	}
}
