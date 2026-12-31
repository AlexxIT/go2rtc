package homekit

import (
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
)

func TestTrackToAudioRTPTime(t *testing.T) {
	conf := &camera.AudioCodecConfiguration{
		CodecType: camera.AudioCodecTypeAACELD,
		CodecParams: []camera.AudioCodecParameters{
			{Channels: 1, SampleRate: []byte{camera.AudioCodecSampleRate16Khz}},
		},
	}

	// AAC-ELD at 16 kHz: 480 samples per frame, 30 ms
	audio := trackToAudio(nil, conf)
	if !reflect.DeepEqual(audio.CodecParams[0].RTPTime, []uint8{camera.RTPTimeAACELD16}) {
		t.Fatal("unexpected audio.CodecParams[0].RTPTime")
	}

	// Opus keeps 20 ms
	track := core.NewReceiver(nil, &core.Codec{Name: core.CodecOpus, ClockRate: 16000, Channels: 1})
	audio = trackToAudio(track, conf)
	if audio.CodecType != byte(camera.AudioCodecTypeOpus) {
		t.Fatal("unexpected audio.CodecType")
	}
	if !reflect.DeepEqual(audio.CodecParams[0].RTPTime, []uint8{20}) {
		t.Fatal("unexpected audio.CodecParams[0].RTPTime")
	}
}
