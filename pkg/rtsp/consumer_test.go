package rtsp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
)

type shortWriteDeadlineConn struct {
	net.Conn
	timeout time.Duration
}

func (c shortWriteDeadlineConn) SetWriteDeadline(time.Time) error {
	return c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
}

func TestPartialWriteClosesConn(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	c := &Conn{conn: shortWriteDeadlineConn{Conn: server, timeout: 50 * time.Millisecond}}
	c.state.Store(StatePlay)
	c.playOK.Store(true)
	codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96}
	handler := c.packetWriter(codec, 0, 96)
	packet := &rtp.Packet{
		Header:  rtp.Header{Marker: true},
		Payload: make([]byte, 20),
	}

	sent := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		handler(packet)
		close(sent)

		handler(packet)
		_ = c.WriteResponse(&tcp.Response{})
	}()

	defer func() {
		_ = client.Close()
		_ = server.Close()
		<-done
	}()

	b := make([]byte, 7)
	_, err := io.ReadFull(client, b)
	if err != nil {
		t.Fatal(err)
	}
	if want, got := []byte{'$', 0, 0, 32}, b[:4]; !bytes.Equal(got, want) {
		t.Fatalf("b[:4] = %x, want %x", got, want)
	}

	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("write timeout")
	}

	// Nothing may follow an incomplete RTSP message.
	n, err := client.Read(make([]byte, 64))
	if got := n; got != 0 {
		t.Fatalf("n = %v, want %v", got, 0)
	}
	if err, want := err, io.EOF; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("writer did not stop")
	}
}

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

func TestAACPacketClock(t *testing.T) {
	// A missing AAC-LC access unit across the 32-bit timestamp wrap.
	stamps := []uint32{0xfffff800, 0xfffffc00, 1024, 2048}
	for _, tc := range []struct {
		name  string
		mode  core.Mode
		query string
		want  []uint32
	}{
		{"default", core.ModePassiveConsumer, "", []uint32{0, 1024, 2048, 3072}},
		{"source", core.ModePassiveConsumer, "aac_clock=source", stamps},
		{"backchannel", core.ModeActiveProducer, "aac_clock=source", []uint32{0, 1024, 2048, 3072}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &interleavedBufferConn{}
			c := &Conn{conn: conn, mode: tc.mode, URL: &url.URL{RawQuery: tc.query}}
			c.state.Store(StatePlay)
			c.playOK.Store(true)
			codec := &core.Codec{Name: core.CodecAAC, ClockRate: 8000, PayloadType: core.PayloadTypeRAW, FmtpLine: aac.FMTP + "1588"}
			write := c.packetWriter(codec, 2, 97)
			for i, ts := range stamps {
				conn.buf.Reset()
				input := &rtp.Packet{Header: rtp.Header{Timestamp: ts}, Payload: []byte{0x42}}
				write(input)
				if conn.buf.Len() < intHdr+rtpHdr {
					t.Fatal("missing interleaved RTP packet")
				}
				var got rtp.Packet
				if err := got.Unmarshal(conn.buf.Bytes()[intHdr:]); err != nil {
					t.Fatal(err)
				}
				if got.Timestamp != tc.want[i] || got.SequenceNumber != uint16(i) {
					t.Fatalf("packet %d: timestamp %d, sequence %d, want %d, %d", i, got.Timestamp, got.SequenceNumber, tc.want[i], i)
				}
				if input.Timestamp != ts || input.Version != aac.RTPPacketVersionAAC {
					t.Fatal("modified shared input packet")
				}
			}
		})
	}
}

func TestPacketWriterSSRC(t *testing.T) {
	for _, tc := range []struct {
		name string
		pt   uint8
		ssrc uint32
	}{
		{"raw", core.PayloadTypeRAW, 0},
		{"rtp without SSRC", 96, 0},
		{"rtp with SSRC", 96, 0x12345678},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &interleavedBufferConn{}
			c := &Conn{conn: conn}
			c.state.Store(StatePlay)
			c.playOK.Store(true)
			codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: tc.pt}
			handler := c.packetWriter(codec, 0, 96)

			payload := []byte{0x65, 0x88, 0x80}
			packet := &rtp.Packet{
				Header:  rtp.Header{Version: 2, Marker: true, SSRC: tc.ssrc},
				Payload: payload,
			}
			if !codec.IsRTP() {
				packet.Version = h264.RTPPacketVersionAVC
				packet.Payload = h264.JoinNALU(payload)
			}

			want := tc.ssrc
			for range 3 {
				conn.buf.Reset()
				handler(packet)
				b := conn.buf.Bytes()
				if got := len(b); got != intHdr+rtpHdr+len(payload) {
					t.Fatalf("len(b) = %v, want %v", got, intHdr+rtpHdr+len(payload))
				}
				if want, got := []byte{'$', 0, 0, byte(rtpHdr + len(payload))}, b[:intHdr]; !bytes.Equal(got, want) {
					t.Fatalf("b[:intHdr] = %x, want %x", got, want)
				}
				var got rtp.Packet
				if err := got.Unmarshal(b[intHdr:]); err != nil {
					t.Fatal(err)
				}
				if got := got.SSRC; got == 0 {
					t.Fatalf("got.SSRC = %v, want nonzero, not %v", got, 0)
				}
				if want == 0 {
					want = got.SSRC
				}
				if want, got := want, got.SSRC; got != want {
					t.Fatalf("got.SSRC = %v, want %v", got, want)
				}
				if want, got := tc.ssrc, packet.SSRC; got != want {
					t.Fatalf("packet.SSRC = %v, want %v", got, want)
				}
				if want, got := payload, got.Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
					t.Fatalf("got.Payload = %x, want %x", got, want)
				}
			}
		})
	}
}

func TestBackchannelWriterTranscode(t *testing.T) {
	conn := &interleavedBufferConn{}
	c := &Conn{conn: conn, mode: core.ModeActiveProducer}
	c.state.Store(StatePlay)
	c.playOK.Store(true)

	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, PayloadType: core.PayloadTypeRAW}
	dst := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
	handler := c.backchannelWriter(dst, src, 2)
	if handler == nil {
		t.Fatal("missing converter")
	}
	// 640 bytes of PCM16 at 16 kHz become 160 bytes of PCMU at 8 kHz.
	// Two packets verify the output clock advances by 160 samples.
	for i := range 2 {
		conn.buf.Reset()
		packet := &rtp.Packet{Header: rtp.Header{Marker: true}, Payload: make([]byte, 640)}
		handler(packet)
		b := conn.buf.Bytes()
		if len(b) != intHdr+rtpHdr+160 || b[0] != '$' || b[1] != 2 || binary.BigEndian.Uint16(b[2:4]) != rtpHdr+160 {
			t.Fatalf("invalid interleaved RTP: %x", b)
		}
		var got rtp.Packet
		if err := got.Unmarshal(b[intHdr:]); err != nil {
			t.Fatal(err)
		}
		if got.PayloadType != dst.PayloadType || got.Timestamp != uint32(i)*160 || !bytes.Equal(got.Payload, bytes.Repeat([]byte{0xff}, 160)) {
			t.Fatalf("unexpected RTP: %+v", got)
		}
		// Other consumers may share the same packet. Conversion must not
		// modify its payload length or timestamp.
		if len(packet.Payload) != 640 || packet.Timestamp != 0 {
			t.Fatal("input packet was modified")
		}
	}
}

func TestBackchannelAACFormat(t *testing.T) {
	dst := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 1, false))
	dst.PayloadType = 97
	dst.Channels = 0
	mono := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 1, false))
	stereo := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 2, false))
	eld := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false))

	if backchannelNeedsTranscode(dst, mono) {
		t.Fatal("compatible AAC must be copied")
	}

	c := &Conn{}
	if !backchannelNeedsTranscode(dst, stereo) || c.backchannelWriter(dst, stereo, 2) == nil {
		t.Fatal("AAC stereo to mono conversion missing")
	}
	if !backchannelNeedsTranscode(dst, eld) || c.backchannelWriter(dst, eld, 2) != nil {
		t.Fatal("incompatible AAC profile accepted")
	}
}
