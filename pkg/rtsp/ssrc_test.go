package rtsp

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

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
				require.Len(t, b, intHdr+rtpHdr+len(payload))
				require.Equal(t, []byte{'$', 0, 0, byte(rtpHdr + len(payload))}, b[:intHdr])
				var got rtp.Packet
				require.NoError(t, got.Unmarshal(b[intHdr:]))
				require.NotZero(t, got.SSRC)
				if want == 0 {
					want = got.SSRC
				}
				require.Equal(t, want, got.SSRC)
				require.Equal(t, tc.ssrc, packet.SSRC)
				require.Equal(t, payload, got.Payload)
			}
		})
	}
}
