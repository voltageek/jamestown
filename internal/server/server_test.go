package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"jamestown/internal/config"
	"jamestown/internal/store"
)

func TestEndToEndPipeline(t *testing.T) {
	cfg, err := config.Parse([]byte(`
title: "Integration Cutover"
server_name: "HQ"
listen: "127.0.0.1:0"
speed_duration_sec: 2
sites:
  - name: "Loopback Branch"
    subnets: ["127.0.0.0/8"]
`))
	if err != nil {
		t.Fatalf("Parse config: %v", err)
	}

	st, err := store.New(filepath.Join(t.TempDir(), "results.jsonl"))
	if err != nil {
		t.Fatalf("New store: %v", err)
	}

	srv, ln, err := New(cfg, st, Options{})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	baseURL := "http://" + ln.Addr().String()
	wsURL := "ws://" + ln.Addr().String() + "/api/ws"

	// 1. Bootstrap auto-detects Loopback Branch + TCP_INFO
	resp, err := http.Get(baseURL + "/api/bootstrap")
	if err != nil {
		t.Fatalf("GET /api/bootstrap: %v", err)
	}
	var boot struct {
		AutoSite string `json:"auto_site"`
		TCPInfo  struct {
			Supported bool `json:"supported"`
			MSS       int  `json:"mss"`
		} `json:"tcp_info"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	resp.Body.Close()
	if boot.AutoSite != "Loopback Branch" {
		t.Fatalf("expected auto_site Loopback Branch, got %q", boot.AutoSite)
	}

	// 2. WebSocket ping + speed queue slot acquisition
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial WS: %v", err)
	}
	defer ws.Close()

	readUntil := func(wantType string) map[string]any {
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var m map[string]any
			if err := ws.ReadJSON(&m); err != nil {
				t.Fatalf("ReadJSON waiting for %s: %v", wantType, err)
			}
			if m["type"] == wantType {
				return m
			}
		}
	}

	_ = readUntil("hello")
	if err := ws.WriteJSON(map[string]any{"type": "ping", "seq": 7, "t": 12.5}); err != nil {
		t.Fatalf("Write ping: %v", err)
	}
	pong := readUntil("pong")
	if int(pong["seq"].(float64)) != 7 {
		t.Fatalf("unexpected pong: %+v", pong)
	}

	if err := ws.WriteJSON(map[string]any{"type": "acquire_speed", "site": "Loopback Branch"}); err != nil {
		t.Fatalf("Write acquire_speed: %v", err)
	}
	ready := readUntil("speed_ready")
	token := ready["token"].(string)
	if token == "" {
		t.Fatalf("empty speed token")
	}

	// 3. WebRTC ICE-Lite UDP DataChannel over single port
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer pc.Close()

	ordered := false
	maxRetr := uint16(0)
	dc, err := pc.CreateDataChannel("probe", &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &maxRetr})
	if err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	dcOpen := make(chan struct{})
	dcEcho := make(chan []byte, 1)
	dc.OnOpen(func() { close(dcOpen) })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) { dcEcho <- msg.Data })

	offer, _ := pc.CreateOffer(nil)
	gather := webrtc.GatheringCompletePromise(pc)
	_ = pc.SetLocalDescription(offer)
	<-gather

	offerReq, _ := json.Marshal(map[string]string{"sdp": pc.LocalDescription().SDP})
	rtcResp, err := http.Post(baseURL+"/api/webrtc/offer", "application/json", bytes.NewReader(offerReq))
	if err != nil || rtcResp.StatusCode != 200 {
		t.Fatalf("POST /api/webrtc/offer failed: %v status=%v", err, rtcResp)
	}
	var ans struct {
		SDP string `json:"sdp"`
	}
	_ = json.NewDecoder(rtcResp.Body).Decode(&ans)
	rtcResp.Body.Close()
	_ = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans.SDP})

	select {
	case <-dcOpen:
	case <-time.After(3 * time.Second):
		t.Fatalf("WebRTC DataChannel failed to open")
	}
	_ = dc.Send([]byte("0123456789abcdef01234567"))
	select {
	case <-dcEcho:
	case <-time.After(2 * time.Second):
		t.Fatalf("WebRTC echo timeout")
	}

	// 4. Download incompressible PRNG stream & Upload server-timed chunks
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	dlReq, _ := http.NewRequestWithContext(dlCtx, http.MethodGet, baseURL+"/api/download?token="+token+"&sec=1", nil)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatalf("GET /api/download: %v", err)
	}
	sample := make([]byte, 4096)
	n, _ := io.ReadFull(dlResp.Body, sample)
	dlResp.Body.Close()
	dlCancel()
	if n != 4096 {
		t.Fatalf("expected 4096 PRNG bytes, got %d", n)
	}
	nonZero := false
	for _, b := range sample {
		if b != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		t.Fatalf("download payload was all zeroes!")
	}

	payload := bytes.Repeat([]byte{0x5a}, 128*1024)
	for i := 0; i < 3; i++ {
		uResp, err := http.Post(baseURL+"/api/upload?token="+token, "application/octet-stream", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("POST /api/upload: %v", err)
		}
		uResp.Body.Close()
		time.Sleep(15 * time.Millisecond)
	}

	// 5. Submit report & verify grading, server-verified upload speed, and CSV export
	lat := 2.4
	down := 150.0
	loss := 0.0
	repBody, _ := json.Marshal(map[string]any{
		"token":      token,
		"site":       "Loopback Branch",
		"conn_type":  "ethernet",
		"note":       "Cutover smoke test",
		"lat_med":    lat,
		"udp_status": "ok",
		"udp_loss":   loss,
		"down":       down,
	})
	repResp, err := http.Post(baseURL+"/api/report", "application/json", bytes.NewReader(repBody))
	if err != nil || repResp.StatusCode != 200 {
		t.Fatalf("POST /api/report: %v", err)
	}
	var saved store.Report
	_ = json.NewDecoder(repResp.Body).Decode(&saved)
	repResp.Body.Close()

	if saved.Status != "healthy" || saved.UpMbps == nil || *saved.UpMbps <= 0 {
		t.Fatalf("expected healthy report with server-timed UpMbps > 0, got %+v", saved)
	}

	csvResp, err := http.Get(baseURL + "/results.csv")
	if err != nil {
		t.Fatalf("GET /results.csv: %v", err)
	}
	csvRaw, _ := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	if !strings.Contains(string(csvRaw), "Loopback Branch") || !strings.Contains(string(csvRaw), "Cutover smoke test") {
		t.Fatalf("CSV missing report row: %s", string(csvRaw))
	}
}
