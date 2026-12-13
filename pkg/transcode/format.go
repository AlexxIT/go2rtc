package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// SameFormat compares concrete PCM sample formats, independent of RTP payload
// types and raw/RTP transport. Codec names distinguish sample encoding and
// byte order. A channel count of zero is treated as mono.
func SameFormat(dst, src *core.Codec) bool {
	return dst != nil && src != nil && dst.Name == src.Name &&
		dst.ClockRate == src.ClockRate && max(dst.Channels, 1) == max(src.Channels, 1)
}

// CanTranscode reports whether the built-in PCM converter supports both
// formats, without allocating a converter during codec negotiation.
// It supports G.711, G.722 and signed 16-bit PCM.
func CanTranscode(dst, src *core.Codec) bool {
	// Restrict conversion to concrete formats up to 48 kHz and two channels.
	// An unspecified clock rate cannot be used to calculate audio frame timing.
	for _, codec := range []*core.Codec{dst, src} {
		if codec == nil {
			return false
		}
		if codec.Name == core.CodecG722 {
			if codec.ClockRate != 8000 || codec.Channels > 1 {
				return false
			}
			continue
		}
		if pcm.BytesPerSample(codec) == 0 || codec.ClockRate == 0 ||
			codec.ClockRate > 48000 || codec.Channels > 2 {
			return false
		}
	}
	// The converter downmixes to mono before resampling and duplicates the
	// mono signal when producing stereo. Do not lose stereo separation
	// when both formats are stereo. Identical formats can be copied.
	return src.Channels < 2 || dst.Channels < 2 || SameFormat(dst, src)
}
