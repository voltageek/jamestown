//go:build linux

package tcpinfo

import (
	"net"
	"syscall"
	"unsafe"
)

// linuxTCPInfo matches the frozen prefix of struct tcp_info in include/uapi/linux/tcp.h (104 bytes).
type linuxTCPInfo struct {
	State          uint8
	CaState        uint8
	Retransmits    uint8
	Probes         uint8
	Backoff        uint8
	Options        uint8
	WScale         uint8
	AppLimited     uint8
	Rto            uint32
	Ato            uint32
	SndMss         uint32
	RcvMss         uint32
	Unacked        uint32
	Sacked         uint32
	Lost           uint32
	Retrans        uint32
	Fackets        uint32
	LastDataSent   uint32
	LastAckSent    uint32
	LastDataRecv   uint32
	LastAckRecv    uint32
	Pmtu           uint32
	RcvSsthresh    uint32
	Rtt            uint32 // microseconds
	Rttvar         uint32 // microseconds
	SndSsthresh    uint32
	SndCwnd        uint32
	Advmss         uint32
	Reordering     uint32
	RcvRtt         uint32
	RcvSpace       uint32
	TotalRetrans   uint32
}

func inspectTCPConn(tc *net.TCPConn) Stats {
	rc, err := tc.SyscallConn()
	if err != nil {
		return Stats{}
	}
	var info linuxTCPInfo
	var out Stats
	_ = rc.Control(func(fd uintptr) {
		infoLen := uint32(unsafe.Sizeof(info))
		_, _, errno := syscall.Syscall6(
			syscall.SYS_GETSOCKOPT,
			fd,
			uintptr(syscall.IPPROTO_TCP),
			uintptr(syscall.TCP_INFO),
			uintptr(unsafe.Pointer(&info)),
			uintptr(unsafe.Pointer(&infoLen)),
			0,
		)
		if errno == 0 && infoLen >= uint32(unsafe.Sizeof(info)) {
			out.Supported = true
			out.MSS = int(info.SndMss)
			out.PMTU = int(info.Pmtu)
			out.RTTMs = float64(info.Rtt) / 1000.0
			out.TotalRetrans = int(info.TotalRetrans)
		}
	})
	return out
}
