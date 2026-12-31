package tutk

import "testing"

func TestWritePacketUnsupportedSession(t *testing.T) {
	c := &Conn{session: NewSession25(nil, make([]byte, 8)), ver: []byte{25}}
	if err := c.WritePacket(make([]byte, 32), make([]byte, 640)); err == nil {
		t.Fatal("WritePacket() = nil, want error")
	}
}
