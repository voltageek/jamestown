package tcpinfo

import (
	"net"
	"runtime"
	"testing"
)

func TestInspectConnLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	done := make(chan Stats, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			close(done)
			return
		}
		defer c.Close()
		done <- InspectConn(c)
	}()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	st := <-done
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if !st.Supported || st.MSS <= 0 {
			t.Fatalf("expected TCP_INFO supported with MSS > 0 on %s, got %+v", runtime.GOOS, st)
		}
	}
}
