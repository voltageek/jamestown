package rtc

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestICELiteUnorderedDataChannelEcho(t *testing.T) {
	svc, err := NewService("127.0.0.1", 0)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Create a standard full-ICE client (simulating a browser over plain HTTP with empty iceServers).
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	clientAPI := webrtc.NewAPI(webrtc.WithSettingEngine(se))

	pc, err := clientAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("client NewPeerConnection: %v", err)
	}
	defer pc.Close()

	ordered := false
	maxRetransmits := uint16(0)
	dc, err := pc.CreateDataChannel("probe", &webrtc.DataChannelInit{
		Ordered:        &ordered,
		MaxRetransmits: &maxRetransmits,
	})
	if err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}

	opened := make(chan struct{})
	replyCh := make(chan []byte, 4)
	dc.OnOpen(func() { close(opened) })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		cp := make([]byte, len(msg.Data))
		copy(cp, msg.Data)
		replyCh <- cp
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	<-gatherDone

	answerSDP, err := svc.AcceptOffer(pc.LocalDescription().SDP)
	if err != nil {
		t.Fatalf("AcceptOffer: %v", err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  answerSDP,
	}); err != nil {
		t.Fatalf("SetRemoteDescription: %v", err)
	}

	select {
	case <-opened:
	case <-time.After(4 * time.Second):
		t.Fatalf("DataChannel did not open against ICE-Lite server")
	}

	// Send a 1400-byte UDP MTU probe frame with a 24-byte header
	pkt := make([]byte, 1400)
	binary.LittleEndian.PutUint32(pkt[0:4], 42)
	if err := dc.Send(pkt); err != nil {
		t.Fatalf("dc.Send: %v", err)
	}

	select {
	case echo := <-replyCh:
		if len(echo) != 1400 {
			t.Fatalf("expected 1400-byte echo, got %d", len(echo))
		}
		if seq := binary.LittleEndian.Uint32(echo[0:4]); seq != 42 {
			t.Fatalf("expected seq 42, got %d", seq)
		}
		if srvTs := binary.LittleEndian.Uint64(echo[16:24]); srvTs == 0 {
			t.Fatalf("expected non-zero server monotonic timestamp")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for 1400-byte UDP echo")
	}
}
