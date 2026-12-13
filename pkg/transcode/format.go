package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/aac"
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
// AAC-LC is supported as an input format.
func CanTranscode(dst, src *core.Codec) bool {
	return canEncode(dst) && canDecode(src)
}

func canDecode(codec *core.Codec) bool {
	return canEncode(codec) || aac.LCConfig(codec) != nil
}

// canEncode reports whether the PCM/G.711/G.722 encoder supports the format.
func canEncode(codec *core.Codec) bool {
	if codec == nil {
		return false
	}

	if codec.Name == core.CodecG722 {
		return codec.ClockRate == 8000 && codec.Channels <= 1
	}

	return pcm.BytesPerSample(codec) != 0 &&
		codec.ClockRate >= 7350 && codec.ClockRate <= 96000 &&
		codec.Channels <= 2
}

// outputCodec resolves the format of a supported conversion. Copy and
// wildcard capability matches are handled separately by matchScore.
func outputCodec(dst, src *core.Codec) *core.Codec {
	if dst.Name == core.CodecFLAC && dst.ClockRate == 0 {
		out := FLACCodec(src)
		if out != nil && out.Match(dst) {
			return out
		}
	} else if CanTranscode(dst, src) {
		return dst
	}
	return nil
}
