package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// FLACCodec describes the output of the verbatim encoder without creating it.
// Preserve the input sample rate and channel count.
func FLACCodec(src *core.Codec) *core.Codec {
	if !canDecode(src) {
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

func flacHandler(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	// Verbatim FLAC preserves the input sample rate and channels.
	if !SameFormat(dst, FLACCodec(src)) {
		return nil
	}

	// PCM and G.711 can be encoded directly without an intermediate buffer.
	if pcm.BytesPerSample(src) != 0 {
		return flac.Encoder(src.Name, dst.ClockRate, dst.Channels, handler)
	}

	linear := &core.Codec{Name: core.CodecPCM, ClockRate: dst.ClockRate, Channels: dst.Channels}
	handler = flac.Encoder(linear.Name, linear.ClockRate, linear.Channels, handler)
	if handler == nil {
		return nil
	}

	return Handler(linear, src, handler)
}
