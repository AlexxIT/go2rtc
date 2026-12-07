package flv

import (
	"bytes"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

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
