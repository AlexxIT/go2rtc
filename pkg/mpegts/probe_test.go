package mpegts

import (
	"bytes"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestProbeReplay(t *testing.T) {
	muxer := NewMuxer()
	pid := muxer.AddTrack(StreamTypePCMATapo, 8000)
	stream := append([]byte(nil), muxer.GetHeader()...)
	stream = append(stream, muxer.GetPayload(pid, 0, []byte{1, 2})...)
	stream = append(stream, muxer.GetPayload(pid, 160, []byte{3, 4})...)

	rd := bytes.NewReader(stream)
	prod, err := Open(rd)
	require.NoError(t, err)
	require.Len(t, prod.Medias, 1)
	require.Equal(t, PacketSize, rd.Len())
	track, err := prod.GetTrack(prod.Medias[0], prod.Medias[0].Codecs[0])
	require.NoError(t, err)
	var packets []*core.Packet
	track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }

	require.ErrorIs(t, prod.Start(), io.EOF)
	require.Len(t, packets, 2)
	require.Equal(t, []byte{1, 2}, packets[0].Payload)
	require.Equal(t, []byte{3, 4}, packets[1].Payload)
	require.Equal(t, uint32(0), packets[0].Timestamp)
	require.Equal(t, uint32(160), packets[1].Timestamp)
	require.Equal(t, packets[0].SequenceNumber+1, packets[1].SequenceNumber)
}
