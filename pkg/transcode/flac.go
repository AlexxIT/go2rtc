package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
)

// FLACCodec describes the output of the verbatim encoder without creating it.
// Keep the existing stereo workaround: interleaved samples are written as
// mono at twice the input rate. True stereo requires a different encoder.
func FLACCodec(src *core.Codec) *core.Codec {
	if !validFormat(src) {
		return nil
	}

	rate := src.SampleRate()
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

	return Handler(dst, src, handler)
}
