package mp4

import (
	"context"
	"encoding/hex"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/stretchr/testify/require"
)

func TestMSEInitUsesH264ParameterSetsFromFirstKeyframe(t *testing.T) {
	// A HomeKit source advertises a profile but does not supply SPS/PPS until
	// its first video packet. Safari decodes using the initialization segment.
	codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW, FmtpLine: "profile-level-id=4d0028"}
	media := &core.Media{Kind: core.KindVideo}
	receiver := core.NewReceiver(media, codec)
	consumer := NewMSEConsumer(nil)
	t.Cleanup(func() { _ = consumer.Stop() })
	require.NoError(t, consumer.AddTrack(media, codec, receiver))

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := consumer.WaitInit(canceled)
	require.ErrorIs(t, err, context.Canceled)

	sps, err := hex.DecodeString("674d0029eca05005ba1000000300100000030320f1831960")
	require.NoError(t, err)
	pps := []byte{0x68, 0xeb, 0xec, 0xb2, 0x2c}
	consumer.Senders[0].Handler(&core.Packet{Payload: h264.JoinNALU(sps, pps, []byte{0x65, 0xb8})})

	contentType, err := consumer.WaitInit(t.Context())
	require.NoError(t, err)
	require.Equal(t, `video/mp4; codecs="avc1.4D0029"`, contentType)
	init, err := consumer.muxer.GetInit()
	require.NoError(t, err)
	require.Contains(t, string(init), string(h264.EncodeConfig(sps, pps)))
	require.Equal(t, "profile-level-id=4d0028", codec.FmtpLine)
}
