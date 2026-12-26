package tutk

import (
	"net"
	"testing"
	"time"
)

// A datagram larger than the old 1200-byte read buffer must not end the
// connection. On Windows such a read failed with WSAEMSGSIZE and the worker
// exited; on Linux it was truncated, so this only fails there on Windows.
func TestWorkerSurvivesLargeDatagram(t *testing.T) {
	camera, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer camera.Close()
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()

	c := &Conn{UDPConn: local, addr: camera.LocalAddr().(*net.UDPAddr)}
	c.session = NewSession16(c, make([]byte, 8))
	go c.worker()

	send := func(msg []byte) {
		t.Helper()
		if _, err := camera.WriteToUDP(TransCodePartial(nil, msg), local.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
	}

	big := make([]byte, 1328) // the size of a TUTK RDT data packet
	copy(big, magic)
	big[8] = 0x18 // ignored by handleMsg
	send(big)

	ping := make([]byte, 24)
	copy(ping, magic)
	ping[8] = 0x28
	send(ping)

	buf := make([]byte, 2048)
	_ = camera.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := camera.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no answer to a ping after a large datagram: %v (conn: %v)", err, c.Error())
	}
	if msg := ReverseTransCodePartial(nil, buf[:n]); len(msg) != 24 || msg[8] != 0x27 {
		t.Fatalf("answer %x, want a 24-byte ping ack", msg)
	}
}
