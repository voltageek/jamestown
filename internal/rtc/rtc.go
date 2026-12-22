package rtc

import (
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/webrtc/v4"
)

// Service runs an embedded ICE-Lite WebRTC DataChannel responder muxed onto a single UDP port.
type Service struct {
	api     *webrtc.API
	udpMux  ice.UDPMux
	udpConn net.PacketConn
	port    int
	t0      time.Time

	mu    sync.Mutex
	peers map[*webrtc.PeerConnection]struct{}
}

// NewService binds UDP on listenHost:port (using MultiUDPMux across all interfaces when listenHost is empty/unspecified)
// and configures an ICE-Lite WebRTC API requiring no external STUN servers.
func NewService(listenHost string, port int) (*Service, error) {
	loggerFactory := logging.NewDefaultLoggerFactory()
	loggerFactory.DefaultLogLevel = logging.LogLevelError

	var udpMux ice.UDPMux
	var rawConn net.PacketConn
	actualPort := port

	ip := net.ParseIP(listenHost)
	if listenHost != "" && ip != nil && !ip.IsUnspecified() {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port})
		if err != nil {
			return nil, fmt.Errorf("listen udp %s:%d: %w", listenHost, port, err)
		}
		rawConn = conn
		actualPort = conn.LocalAddr().(*net.UDPAddr).Port
		udpMux = webrtc.NewICEUDPMux(loggerFactory.NewLogger("ice"), conn)
	} else {
		mux, err := ice.NewMultiUDPMuxFromPort(
			port,
			ice.UDPMuxFromPortWithLoopback(),
			ice.UDPMuxFromPortWithLogger(loggerFactory.NewLogger("ice")),
			ice.UDPMuxFromPortWithReadBufferSize(2*1024*1024),
			ice.UDPMuxFromPortWithWriteBufferSize(2*1024*1024),
		)
		if err != nil {
			return nil, fmt.Errorf("bind multi-interface udp port %d: %w", port, err)
		}
		udpMux = mux
		addrs := mux.GetListenAddresses()
		if len(addrs) > 0 {
			if ua, ok := addrs[0].(*net.UDPAddr); ok {
				actualPort = ua.Port
			}
		}
	}

	se := webrtc.SettingEngine{
		LoggerFactory: loggerFactory,
	}
	se.SetLite(true)
	se.SetIncludeLoopbackCandidate(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetICEUDPMux(udpMux)
	se.SetICETimeouts(4*time.Second, 8*time.Second, 1*time.Second)
	_ = se.SetAnsweringDTLSRole(webrtc.DTLSRoleServer)

	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	return &Service{
		api:     api,
		udpMux:  udpMux,
		udpConn: rawConn,
		port:    actualPort,
		t0:      time.Now(),
		peers:   make(map[*webrtc.PeerConnection]struct{}),
	}, nil
}

// Port returns the bound UDP port number.
func (s *Service) Port() int {
	return s.port
}

// AcceptOffer processes a browser SDP offer and returns an ICE-Lite SDP answer with embedded host UDP candidates.
func (s *Service) AcceptOffer(offerSDP string) (string, error) {
	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", fmt.Errorf("new peer connection: %w", err)
	}

	s.trackPeer(pc)

	// Hard session lifetime cap (20s) so short UDP probes never leak resources.
	lifetime := time.AfterFunc(20*time.Second, func() {
		s.closePeer(pc)
	})

	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		switch state {
		case webrtc.ICEConnectionStateFailed, webrtc.ICEConnectionStateClosed, webrtc.ICEConnectionStateDisconnected:
			lifetime.Stop()
			s.closePeer(pc)
		}
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if len(msg.Data) >= 24 {
				// Stamp server monotonic receive timestamp (microseconds) at offset [16:24] before echoing.
				buf := make([]byte, len(msg.Data))
				copy(buf, msg.Data)
				nowUs := uint64(time.Since(s.t0).Microseconds())
				binary.LittleEndian.PutUint64(buf[16:24], nowUs)
				_ = dc.Send(buf)
				return
			}
			_ = dc.Send(msg.Data)
		})
	})

	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerSDP,
	}
	if err := pc.SetRemoteDescription(offer); err != nil {
		lifetime.Stop()
		s.closePeer(pc)
		return "", fmt.Errorf("set remote description: %w", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		lifetime.Stop()
		s.closePeer(pc)
		return "", fmt.Errorf("create answer: %w", err)
	}

	gatherComplete := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		lifetime.Stop()
		s.closePeer(pc)
		return "", fmt.Errorf("set local description: %w", err)
	}

	select {
	case <-gatherComplete:
	case <-time.After(2 * time.Second):
	}

	local := pc.LocalDescription()
	if local == nil {
		lifetime.Stop()
		s.closePeer(pc)
		return "", fmt.Errorf("missing local description")
	}
	return local.SDP, nil
}

func (s *Service) trackPeer(pc *webrtc.PeerConnection) {
	s.mu.Lock()
	s.peers[pc] = struct{}{}
	s.mu.Unlock()
}

func (s *Service) closePeer(pc *webrtc.PeerConnection) {
	s.mu.Lock()
	_, ok := s.peers[pc]
	if ok {
		delete(s.peers, pc)
	}
	s.mu.Unlock()
	if ok {
		_ = pc.Close()
	}
}

// Close shuts down active WebRTC sessions and closes the UDP mux.
func (s *Service) Close() error {
	s.mu.Lock()
	peers := make([]*webrtc.PeerConnection, 0, len(s.peers))
	for pc := range s.peers {
		peers = append(peers, pc)
	}
	s.peers = make(map[*webrtc.PeerConnection]struct{})
	s.mu.Unlock()

	for _, pc := range peers {
		_ = pc.Close()
	}
	var err error
	if s.udpMux != nil {
		err = s.udpMux.Close()
	}
	if s.udpConn != nil {
		_ = s.udpConn.Close()
	}
	return err
}
