package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// FLACCodec describes the output of the verbatim encoder without creating it.
// Keep the existing stereo workaround: interleaved samples are written as
// mono at twice the input rate. True stereo requires a different encoder.
func FLACCodec(src *core.Codec) *core.Codec {
	if src == nil {
		return nil
	}

	if src.Name == core.CodecG722 {
		if !pcm.CanTranscode(src, src) {
			return nil
		}
		return &core.Codec{Name: core.CodecFLAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW}
	}

	if pcm.BytesPerSample(src) == 0 || src.Channels > 2 || src.ClockRate > 96000 {
		return nil
	}

	rate := src.ClockRate
	if src.Channels == 2 {
		rate *= 2
	}
	if !flac.SupportsRate(rate) {
		return nil
	}

	return &core.Codec{Name: core.CodecFLAC, ClockRate: rate, Channels: 1, PayloadType: core.PayloadTypeRAW}
}

// FLACEncoder converts G.722 to PCM before verbatim FLAC encoding.
func FLACEncoder(codecName string, clockRate uint32, handler core.HandlerFunc) core.HandlerFunc {
	if codecName != core.CodecG722 {
		return flac.Encoder(codecName, clockRate, handler)
	}

	src := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: clockRate}
	handler = flac.Encoder(dst.Name, dst.ClockRate, handler)
	if handler == nil {
		return nil
	}

	return pcm.TranscodeHandler(dst, src, handler)
}
