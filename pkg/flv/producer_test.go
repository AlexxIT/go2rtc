package flv

import (
	"bytes"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/stretchr/testify/require"
)

func TestTimeToRTP(t *testing.T) {
	// Reolink camera has 20 FPS
	// Video timestamp increases by 50ms, SampleRate 90000, RTP timestamp increases by 4500
	// Audio timestamp increases by 64ms, SampleRate 16000, RTP timestamp increases by 1024
	frameN := 1
	for i := 0; i < 32; i++ {
		// 1000ms/(90000/4500) = 50ms
		require.Equal(t, uint32(frameN*4500), TimeToRTP(uint32(frameN*50), 90000))
		// 1000ms/(16000/1024) = 64ms
		require.Equal(t, uint32(frameN*1024), TimeToRTP(uint32(frameN*64), 16000))
		frameN *= 2
	}
}

// Some RTMP servers send a tag with zero data size before the codec headers.
// probe and Start read the payload, so readPacket must skip it.
func TestReadPacketSkipsEmptyTag(t *testing.T) {
	for _, tagType := range []byte{TagAudio, TagVideo, TagData} {
		var b []byte
		b = append(b, 0, 0, 0, 0)                            // previous tag size
		b = append(b, tagType, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0) // empty tag
		b = append(b, 0, 0, 0, 11)                           // previous tag size
		b = append(b, TagVideo, 0, 0, 2, 0x01, 0x02, 0x03, 0x04, 0, 0, 0)
		b = append(b, 0x17, 0x00)

		c := &Producer{rd: bytes.NewReader(b)}
		pkt, err := c.readPacket()
		require.NoError(t, err)
		require.Equal(t, uint8(TagVideo), pkt.PayloadType)
		require.Equal(t, uint32(0x04010203), pkt.Timestamp)
		require.Equal(t, []byte{0x17, 0x00}, pkt.Payload)
	}
}

func TestStartSkipsEmptyVideoFrames(t *testing.T) {
	header := []byte{0x17, PacketTypeAVCNALU, 0, 0, 0}
	idr := h264.JoinNALU([]byte{0x65, 0x88})
	var stream []byte
	for _, payload := range [][]byte{
		header[:2],
		header,
		append(bytes.Clone(header), 0, 0, 0),
		append(append(bytes.Clone(header), 0, 0, 0, 0), idr...),
	} {
		stream = append(stream, 0, 0, 0, 0) // previous tag size
		stream = append(stream, TagVideo, 0, 0, byte(len(payload)), 0, 0, 10, 0, 0, 0, 0)
		stream = append(stream, payload...)
	}

	track := core.NewReceiver(&core.Media{Kind: core.KindVideo}, &core.Codec{Name: core.CodecH264, ClockRate: 90000})
	var packets []*core.Packet
	track.Input = func(packet *core.Packet) {
		packets = append(packets, packet)
	}
	prod := &Producer{rd: bytes.NewReader(stream), video: track}

	require.ErrorIs(t, prod.Start(), io.EOF)
	require.Len(t, packets, 1)
	require.Equal(t, idr, packets[0].Payload)
	require.Equal(t, uint32(900), packets[0].Timestamp)
}

func TestProbeReplay(t *testing.T) {
	stream := []byte{'F', 'L', 'V', 1, 4, 0, 0, 0, 9}
	add := func(tag byte, ts byte, payload []byte) {
		stream = append(stream, 0, 0, 0, 0) // previous tag size
		stream = append(stream, tag, 0, 0, byte(len(payload)), 0, 0, ts, 0, 0, 0, 0)
		stream = append(stream, payload...)
	}
	add(TagAudio, 0, []byte{0xAF, 0, 0x12, 0x10}) // AAC config
	add(TagAudio, 10, []byte{0xAF, 1, 0x11})      // consumed during probe
	add(TagData, 0, []byte("onMetaData audiocodecid"))
	add(TagAudio, 20, []byte{0xAF, 1, 0x22}) // read after probe

	rd := bytes.NewReader(stream)
	prod, err := Open(rd)
	require.NoError(t, err)
	require.Len(t, prod.Medias, 1)
	require.Equal(t, core.CodecAAC, prod.Medias[0].Codecs[0].Name)
	require.Positive(t, rd.Len())
	track, err := prod.GetTrack(prod.Medias[0], prod.Medias[0].Codecs[0])
	require.NoError(t, err)
	var packets []*core.Packet
	track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }

	require.ErrorIs(t, prod.Start(), io.EOF)
	require.Len(t, packets, 2)
	require.Equal(t, []byte{0x11}, packets[0].Payload)
	require.Equal(t, []byte{0x22}, packets[1].Payload)
	require.Equal(t, uint32(441), packets[0].Timestamp)
	require.Equal(t, uint32(882), packets[1].Timestamp)
}

func TestProbeEmptyTagsLimit(t *testing.T) {
	stream := []byte{'F', 'L', 'V', 1, 4, 0, 0, 0, 9}
	// Empty tags are skipped inside readPacket and never enter Probe.
	stream = append(stream, make([]byte, core.ProbeSize+30)...)
	rd := bytes.NewReader(stream)
	if _, err := Open(rd); err == nil {
		t.Fatal("expected probe to fail")
	}
	if rd.Len() != 30 {
		t.Fatalf("unread bytes = %d, want 30", rd.Len())
	}
}
