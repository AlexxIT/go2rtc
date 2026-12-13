package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
)

// FLACCodec describes the output of the verbatim encoder without creating it.
// Preserve the input sample rate and channel count.
func FLACCodec(src *core.Codec) *core.Codec {
	if !validFormat(src) {
		return nil
	}

	rate := src.SampleRate()
	if !flac.SupportsRate(rate) {
		return nil
	}

	return &core.Codec{
		Name:        core.CodecFLAC,
		ClockRate:   rate,
		Channels:    max(src.Channels, 1),
		PayloadType: core.PayloadTypeRAW,
	}
}

// FLACEncoder converts G.722 to PCM before verbatim FLAC encoding.
func FLACEncoder(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	if src.Name != core.CodecG722 {
		return flac.Encoder(src.Name, dst.ClockRate, dst.Channels, handler)
	}

	linear := &core.Codec{Name: core.CodecPCM, ClockRate: dst.ClockRate, Channels: dst.Channels}
	handler = flac.Encoder(linear.Name, linear.ClockRate, linear.Channels, handler)
	if handler == nil {
		return nil
	}

	return Handler(linear, src, handler)
}
