package webrtc

import (
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/require"
)

// browserMicOffer is an offer like a browser's with a microphone: audio to receive,
// and a send-only microphone line that offers Opus, G.722, PCMU and PCMA.
func browserMicOffer(t *testing.T) string {
	t.Helper()
	m := &webrtc.MediaEngine{}
	for _, c := range []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, PayloadType: 111},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeG722, ClockRate: 8000}, PayloadType: 9},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, PayloadType: 0},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8},
	} {
		require.NoError(t, m.RegisterCodec(c, webrtc.RTPCodecTypeAudio))
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m)).NewPeerConnection(webrtc.Configuration{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })
	_, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	require.NoError(t, err)
	mic, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", "browser")
	require.NoError(t, err)
	_, err = pc.AddTransceiverFromTrack(mic, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	require.NoError(t, err)
	offer, err := pc.CreateOffer(nil)
	require.NoError(t, err)
	return offer.SDP
}

// micAnswer negotiates the browser offer against a backchannel that accepts codecs, as
// streams.AddConsumer does, and returns the codec chosen and the answer's microphone line.
func micAnswer(t *testing.T, codecs ...*core.Codec) (*core.Codec, string) {
	t.Helper()
	api, err := NewAPI()
	require.NoError(t, err)
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })
	conn := NewConn(pc)
	conn.Mode = core.ModePassiveConsumer
	require.NoError(t, conn.SetOffer(browserMicOffer(t)))

	backchannel := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: codecs}
	var chosen *core.Codec
	for _, media := range conn.GetMedias() {
		if media.Kind != core.KindAudio || media.Direction != core.DirectionRecvonly {
			continue
		}
		_, codec := backchannel.MatchMedia(media)
		require.NotNil(t, codec, "no codec for the microphone")
		_, err = conn.GetTrack(media, codec)
		require.NoError(t, err)
		chosen = codec
	}
	require.NotNil(t, chosen)

	answer, err := conn.GetAnswer()
	require.NoError(t, err)
	for _, section := range strings.Split(answer, "m=")[1:] {
		if strings.HasPrefix(section, "audio") && strings.Contains(section, "a=recvonly") {
			return chosen, section
		}
	}
	t.Fatalf("no receive-only audio line in the answer:\n%s", answer)
	return nil, ""
}

// A backchannel that takes G.722 (an RTSP camera listing it first, for example) must get G.722
// from a browser. Without the codec registered, the answer offered Opus instead, and the
// browser sent Opus that the camera could not play.
func TestMicrophoneNegotiatesG722(t *testing.T) {
	codec, line := micAnswer(t,
		&core.Codec{Name: core.CodecG722, ClockRate: 8000, Channels: 1},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1},
	)
	require.Equal(t, core.CodecG722, codec.Name)
	require.Contains(t, line, "G722/8000")
	require.True(t, strings.HasPrefix(line, "audio 9 UDP/TLS/RTP/SAVPF 9\r\n"), "answer line: %q", strings.SplitN(line, "\r\n", 2)[0])
}

// A G.711-only backchannel keeps G.711.
func TestMicrophoneKeepsPCMA(t *testing.T) {
	codec, line := micAnswer(t, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1})
	require.Equal(t, core.CodecPCMA, codec.Name)
	require.True(t, strings.HasPrefix(line, "audio 9 UDP/TLS/RTP/SAVPF 8\r\n"), "answer line: %q", strings.SplitN(line, "\r\n", 2)[0])
}
