package rtsp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

type interleavedBufferConn struct {
	net.Conn
	buf bytes.Buffer
}

func (c *interleavedBufferConn) Write(b []byte) (int, error) {
	return c.buf.Write(b)
}

func (c *interleavedBufferConn) SetWriteDeadline(time.Time) error { return nil }

func TestInterleavedPacketSize(t *testing.T) {
	conn := &interleavedBufferConn{}
	c := &Conn{conn: conn}
	c.state.Store(StatePlay)
	c.playOK.Store(true)
	handler := c.packetWriter(&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}, 0, 0)

	for _, size := range []int{maxInterleavedSize, maxInterleavedSize + 1, rtpHdr + 1} {
		conn.buf.Reset()
		payload := bytes.Repeat([]byte{0x42}, size-rtpHdr)
		handler(&rtp.Packet{Header: rtp.Header{Marker: true}, Payload: payload})
		b := conn.buf.Bytes()
		if size > maxInterleavedSize {
			if len(b) != 0 {
				t.Fatal("oversized packet was written")
			}
			continue
		}
		if len(b) != intHdr+size || b[0] != '$' || b[1] != 0 || int(binary.BigEndian.Uint16(b[2:4])) != size {
			t.Fatalf("invalid interleaved framing for RTP size %d (wrote %d bytes)", size, len(b))
		}
		var packet rtp.Packet
		if err := packet.Unmarshal(b[intHdr:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(packet.Payload, payload) {
			t.Fatal("RTP payload changed")
		}
	}
}

func TestWriteInterleavedDataBounds(t *testing.T) {
	c := &Conn{Transport: "udp"}
	for _, data := range [][]byte{
		{'$', 0, 0},
		{'$', 0, 0, 2, 1},
		{'$', 0, 0xff, 0xff},
	} {
		if err := c.writeInterleavedData(data); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected truncated data error, got %v", err)
		}
	}
	if err := c.writeInterleavedData([]byte{'x', 0, 0, 0}); err == nil {
		t.Fatal("invalid header accepted")
	}

	// Use an uninitialized UDP socket so the write fails without opening a socket.
	// The parser must reach WriteToUDP without overflowing its slice bounds.
	c.udpConn = []*net.UDPConn{{}}
	c.udpAddr = []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 9}}
	for size := maxInterleavedSize - 3; size <= maxInterleavedSize; size++ {
		data := make([]byte, intHdr+size)
		data[0] = '$'
		binary.BigEndian.PutUint16(data[2:4], uint16(size))
		if err := c.writeInterleavedData(data); !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("RTP size %d: expected UDP write error, got %v", size, err)
		}
	}
}
