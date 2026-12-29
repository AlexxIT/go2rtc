package tutk

import (
	"net"
	"testing"
	"time"
)

func TestConnectRemoteSkipsTruncatedResponse(t *testing.T) {
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	local, remote := listen(), listen()
	c := &Conn{UDPConn: local, addr: remote.LocalAddr().(*net.UDPAddr)}

	// Response type without the remote address.
	res := make([]byte, 16)
	copy(res[8:], "\x01\x03\x43")
	if _, err := remote.WriteToUDP(TransCodePartial(nil, res), local.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}

	_ = c.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if err := c.connectRemote("", make([]byte, 8)); err == nil {
		t.Fatal("connectRemote() err = nil, want timeout")
	}
}
