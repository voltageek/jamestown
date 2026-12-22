//go:build !linux && !windows

package tcpinfo

import "net"

func inspectTCPConn(_ *net.TCPConn) Stats {
	return Stats{}
}
