package mp4

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/stretchr/testify/require"
)

type mseTestWriter func([]byte) (int, error)

func (w mseTestWriter) Write(data []byte) (int, error) { return w(data) }

func TestMSEInitUsesInBandH264Configuration(t *testing.T) {
	codec := &core.Codec{
		Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW,
		FmtpLine: "profile-level-id=4d0028",
	}
	media := &core.Media{Kind: core.KindVideo}
	receiver := core.NewReceiver(media, codec)
	consumer := NewConsumer(nil)
	t.Cleanup(func() { _ = consumer.Stop() })
	require.NoError(t, consumer.AddTrack(media, codec, receiver))

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	err := consumer.WriteMSETo(canceled, &core.OnceBuffer{}, func(string) {
		t.Error("announced the stream before receiving its first keyframe")
	})
	require.ErrorIs(t, err, context.Canceled)

	sps, err := hex.DecodeString("674d0029eca05005ba1000000300100000030320f1831960")
	require.NoError(t, err)
	pps := []byte{0x68, 0xeb, 0xec, 0xb2, 0x2c}
	consumer.Senders[0].Handler(&core.Packet{Payload: h264.JoinNALU(sps, pps, []byte{0x65, 0xb8})})

	var events []string
	sink := mseTestWriter(func(data []byte) (int, error) {
		if bytes.Contains(data, []byte("avcC")) {
			require.True(t, bytes.Contains(data, h264.EncodeConfig(sps, pps)), "avcC must contain the source SPS/PPS")
			events = append(events, "init")
			return len(data), nil
		}
		require.Contains(t, string(data), "mdat")
		events = append(events, "fragment")
		return 0, io.EOF
	})
	err = consumer.WriteMSETo(t.Context(), sink, func(contentType string) {
		require.Equal(t, `video/mp4; codecs="avc1.4D0029"`, contentType)
		events = append(events, "mime")
	})
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, []string{"mime", "init", "fragment"}, events)
	require.Equal(t, "profile-level-id=4d0028", codec.FmtpLine)
}
