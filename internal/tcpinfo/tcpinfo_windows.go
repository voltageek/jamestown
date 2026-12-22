//go:build windows

package tcpinfo

import (
	"net"
	"syscall"
	"unsafe"
)

// SIO_TCP_INFO = _WSAIORW(IOC_VENDOR, 39) = 0x80000000 | 0x40000000 | 0x18000000 | 39 = 0xD8000027
const sioTCPInfo = 0xD8000027

// windowsTCPInfoV0 matches TCP_INFO_v0 from mstcpip.h (Windows 10 1703+ / Server 2019+).
type windowsTCPInfoV0 struct {
	State             uint32
	Mss               uint32
	ConnectionTimeMs  uint64
	TimestampsEnabled uint8
	_                 [3]byte
	RttUs             uint32
	MinRttUs          uint32
	BytesInFlight     uint32
	Cwnd              uint32
	SndWnd            uint32
	RcvWnd            uint32
	RcvBuf            uint32
	BytesOut          uint64
	BytesIn           uint64
	BytesReordered    uint32
	BytesRetrans      uint32
	FastRetrans       uint32
	DupAcksIn         uint32
	TimeoutEpisodes   uint32
	SynRetrans        uint8
	_                 [3]byte
}

func inspectTCPConn(tc *net.TCPConn) Stats {
	rc, err := tc.SyscallConn()
	if err != nil {
		return Stats{}
	}
	var info windowsTCPInfoV0
	var out Stats
	_ = rc.Control(func(fd uintptr) {
		var version uint32 = 0
		var bytesReturned uint32
		err := syscall.WSAIoctl(
			syscall.Handle(fd),
			sioTCPInfo,
			(*byte)(unsafe.Pointer(&version)),
			uint32(unsafe.Sizeof(version)),
			(*byte)(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
			&bytesReturned,
			nil,
			0,
		)
		if err == nil && bytesReturned >= uint32(unsafe.Sizeof(info)) {
			out.Supported = true
			out.MSS = int(info.Mss)
			out.RTTMs = float64(info.RttUs) / 1000.0
			retrans := int(info.FastRetrans + info.TimeoutEpisodes)
			if info.Mss > 0 {
				bySeg := int(info.BytesRetrans / info.Mss)
				if bySeg > retrans {
					retrans = bySeg
				}
			}
			out.TotalRetrans = retrans
		}
	})
	return out
}
