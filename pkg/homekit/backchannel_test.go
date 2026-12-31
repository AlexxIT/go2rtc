package homekit

import (
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
)

func audioConfig(codecType byte, rates ...byte) camera.AudioCodecConfiguration {
	return camera.AudioCodecConfiguration{
		CodecType:   codecType,
		CodecParams: []camera.AudioCodecParameters{{Channels: 1, SampleRate: rates}},
	}
}

func TestBackchannelMedia(t *testing.T) {
	withSpeaker := &hap.Accessory{Services: []*hap.Service{{Type: "110"}, {Type: typeSpeaker}}}
	withoutSpeaker := &hap.Accessory{Services: []*hap.Service{{Type: "110"}}}

	eld := []camera.AudioCodecConfiguration{audioConfig(camera.AudioCodecTypeAACELD, camera.AudioCodecSampleRate16Khz)}
	both := []camera.AudioCodecConfiguration{
		audioConfig(camera.AudioCodecTypeOpus, camera.AudioCodecSampleRate16Khz, camera.AudioCodecSampleRate24Khz),
		audioConfig(camera.AudioCodecTypeAACELD, camera.AudioCodecSampleRate16Khz),
	}

	if backchannelMedia(withoutSpeaker, eld) != nil {
		t.Fatal("expected nil")
	}

	// AAC-ELD only (e.g. Aqara G410): the camera's own codec, nothing else
	media := backchannelMedia(withSpeaker, eld)
	if media.Direction != core.DirectionSendonly {
		t.Fatal("unexpected media.Direction")
	}
	if len(media.Codecs) != 1 {
		t.Fatal("unexpected length")
	}
	if media.Codecs[0].Name != core.CodecELD {
		t.Fatal("unexpected media.Codecs[0].Name")
	}
	if media.Codecs[0].ClockRate != uint32(16000) {
		t.Fatal("unexpected media.Codecs[0].ClockRate")
	}
	if media.Codecs[0].FmtpLine == "" {
		t.Fatal("AAC-ELD requires a frame length for RTP packetisation")
	}

	// Opus once, with the 48 kHz RTP clock a WebRTC microphone uses
	media = backchannelMedia(withSpeaker, both)
	if len(media.Codecs) != 2 {
		t.Fatal("unexpected length")
	}
	if !reflect.DeepEqual(media.Codecs[0], &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}) {
		t.Fatal("unexpected media.Codecs[0]")
	}
	if media.MatchCodec(&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}) == nil {
		t.Fatal("missing matching codec")
	}
	if media.MatchCodec(&core.Codec{Name: core.CodecPCMA, ClockRate: 8000}) != nil {
		t.Fatal("expected nil")
	}
}

func TestBackchannelToAudio(t *testing.T) {
	codecs := []camera.AudioCodecConfiguration{
		audioConfig(camera.AudioCodecTypeAACELD, camera.AudioCodecSampleRate16Khz),
		audioConfig(camera.AudioCodecTypeOpus, camera.AudioCodecSampleRate24Khz, camera.AudioCodecSampleRate16Khz),
	}

	audio := backchannelToAudio(core.CodecOpus, codecs)
	if audio.CodecType != byte(camera.AudioCodecTypeOpus) {
		t.Fatal("unexpected audio.CodecType")
	}
	if !reflect.DeepEqual(audio.CodecParams[0].SampleRate, []byte{camera.AudioCodecSampleRate16Khz}) {
		t.Fatal("unexpected audio.CodecParams[0].SampleRate")
	}
	if !reflect.DeepEqual(audio.CodecParams[0].RTPTime, []uint8{20}) {
		t.Fatal("unexpected audio.CodecParams[0].RTPTime")
	}

	audio = backchannelToAudio(core.CodecELD, codecs)
	if audio.CodecType != byte(camera.AudioCodecTypeAACELD) {
		t.Fatal("unexpected audio.CodecType")
	}
	if !reflect.DeepEqual(audio.CodecParams[0].RTPTime, []uint8{camera.RTPTimeAACELD16}) {
		t.Fatal("unexpected audio.CodecParams[0].RTPTime")
	}

	// the camera's list isn't changed
	if len(codecs[1].CodecParams[0].SampleRate) != 2 {
		t.Fatal("unexpected length")
	}

	if backchannelToAudio(core.CodecPCMA, codecs) != nil {
		t.Fatal("expected nil")
	}
}

func TestBackchannelAfterStart(t *testing.T) {
	session := &srtp.Session{}
	c := &Client{}

	// live view started with AAC-ELD, then a microphone is added
	c.startedAudio = session
	c.startedCodec = core.CodecELD

	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly}
	codec := &core.Codec{Name: core.CodecELD, ClockRate: 16000, Channels: 1}
	track := core.NewReceiver(media, &core.Codec{Name: core.CodecELD, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW})
	if err := c.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	if session != c.backchannelSession.Load() {
		t.Fatal("unexpected session")
	}

	// another codec than the stream's isn't sent
	c = &Client{startedAudio: session, startedCodec: core.CodecOpus}
	if err := c.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	if c.backchannelSession.Load() != nil {
		t.Fatal("expected nil")
	}

	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
}
