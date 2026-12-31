package tutk

import (
	"net"
	"testing"
)

// discardConn accepts the session replies.
type discardConn struct {
	net.Conn
}

func (discardConn) Write(b []byte) (int, error) {
	return len(b), nil
}

func TestSession25RejectsTruncatedCommands(t *testing.T) {
	tests := []struct {
		name string
		chID byte
		cmd  []byte
		want int
	}{
		{"empty ch0", 0, nil, msgUnknown},
		{"empty ch1", 1, nil, msgUnknown},
		{"command without header", 0, []byte{0x00, 0x70, 0x0b, 0x00}, msgUnknown},
		{"command without ctrl type", 0, append([]byte{0x00, 0x70, 0x0b, 0x00}, make([]byte, cmdHdrSize25-4)...), msgUnknown},
		{"counters", 0, []byte{0x09, 0x00, 0x0b, 0x00}, msgUnknown},
		{"0a08", 0, []byte{0x0a, 0x08, 0x0b, 0x00}, msgUnknown},
		{"client start2", 1, []byte{0x00, 0x20, 0x0b, 0x00}, msgUnknown},
		{"chunk", 0, []byte{0x07, 0x00, 0x0b, 0x00}, msgMediaLost},
		{"chunk with long header", 0, append([]byte{0x07, 0x08, 0x0b, 0x00}, make([]byte, 24)...), msgMediaLost},
		// Last chunk of a frame without the 32 byte packet header.
		{"frame", 0, append([]byte{0x07, 0x01, 0x0b, 0x00}, make([]byte, 24+31)...), msgMediaLost},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := NewSession25(discardConn{}, make([]byte, 8))
			if got := s.SessionRead(test.chID, test.cmd); got != test.want {
				t.Fatalf("SessionRead() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestHandleMsgRejectsTruncatedHeader(t *testing.T) {
	c := &Conn{session: NewSession25(discardConn{}, make([]byte, 8))}

	msg := make([]byte, msgHhrSize-1)
	msg[8] = 0x08

	if got := c.handleMsg(msg); got != msgUnknown {
		t.Fatalf("handleMsg() = %d, want msgUnknown (%d)", got, msgUnknown)
	}
}
