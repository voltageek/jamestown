package tcpinfo

import (
	"context"
	"net"
	"net/http"
)

type connContextKey struct{}

// Stats holds unprivileged kernel TCP socket metrics for an accepted connection.
type Stats struct {
	Supported    bool    `json:"supported"`
	MSS          int     `json:"mss,omitempty"`
	PMTU         int     `json:"pmtu,omitempty"`
	RTTMs        float64 `json:"rtt_ms,omitempty"`
	TotalRetrans int     `json:"total_retrans"`
}

// SaveConnInContext attaches the accepted net.Conn to an http.Server request context.
func SaveConnInContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connContextKey{}, c)
}

// InspectRequest reads kernel TCP_INFO from the underlying TCP socket of an HTTP request.
func InspectRequest(r *http.Request) Stats {
	if r == nil {
		return Stats{}
	}
	v := r.Context().Value(connContextKey{})
	if v == nil {
		return Stats{}
	}
	c, ok := v.(net.Conn)
	if !ok {
		return Stats{}
	}
	return InspectConn(c)
}

// InspectConn unwraps a *net.TCPConn and queries platform TCP_INFO.
func InspectConn(c net.Conn) Stats {
	tc, ok := c.(*net.TCPConn)
	if !ok || tc == nil {
		return Stats{}
	}
	return inspectTCPConn(tc)
}
