package baichuan

import (
	"context"
	"io"
	"net"
	"testing"
)

func quickACKPair(t testing.TB) (*net.TCPConn, net.Conn, uint16) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	conn, err := net.Dial("tcp", l.Addr().String())
	requireNoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	peer, err := l.Accept()
	requireNoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	return conn.(*net.TCPConn), peer, uint16(l.Addr().(*net.TCPAddr).Port)
}

func TestQuickACKTCP(t *testing.T) {
	conn, peer, port := quickACKPair(t)
	c := newQuickACKConn(conn).(*quickACKConn)
	requireNoError(t, c.force())
	if _, err := peer.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 3)
	if n, err := io.ReadFull(c, b); n != 3 || err != nil || string(b) != "abc" {
		t.Fatalf("read=%d/%v", n, err)
	}
	for _, enabled := range []bool{false, true} {
		cfg := NewConfig("127.0.0.1", "", "")
		cfg.Port, cfg.TCPQuickACK = port, enabled
		transport, err := dialTCP(context.Background(), cfg)
		requireNoError(t, err)
		_, wrapped := transport.(*quickACKConn)
		_ = transport.Close()
		if wrapped != enabled {
			t.Fatalf("wrapped=%t enabled=%t", wrapped, enabled)
		}
	}
}
