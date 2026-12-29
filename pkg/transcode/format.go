package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// SameFormat compares concrete audio formats. A channel count of zero is
// treated as mono. RTP payload types do not affect format compatibility.
func SameFormat(dst, src *core.Codec) bool {
	if dst == nil || src == nil || dst.Name != src.Name ||
		dst.ClockRate != src.ClockRate || max(dst.Channels, 1) != max(src.Channels, 1) {
		return false
	}

	if dst.Name == core.CodecAAC {
		return aac.SameConfig(dst, src)
	}
	return true
}

// CanTranscode reports whether the native transcoder supports both
// formats, without allocating a converter during codec negotiation.
// Handler supports both raw AAC-LC access units and AAC-hbr RTP output.
func CanTranscode(dst, src *core.Codec) bool {
	if !canDecode(src) || !canEncode(dst) {
		return false
	}

	// FLAC conversion does not resample or change the channel count.
	if dst.Name == core.CodecFLAC {
		return dst.ClockRate == src.SampleRate() && max(dst.Channels, 1) == max(src.Channels, 1)
	}

	return true
}

// validCommonFormat reports the PCM, G.711 and G.722 formats supported
// in both directions.
// G.722 uses an 8 kHz RTP clock for 16 kHz mono audio.
func validCommonFormat(codec *core.Codec) bool {
	if codec.Name == core.CodecG722 {
		return codec.ClockRate == 8000 && codec.Channels <= 1
	}

	// Native PCM and G.711 conversion supports mono and stereo.
	return pcm.Is(codec) && codec.ClockRate >= 7350 && codec.ClockRate <= 96000 && codec.Channels <= 2
}

// OutputCodec resolves a requested conversion to a concrete output format.
// Copy-compatible codecs do not require this function.
func OutputCodec(dst, src *core.Codec) *core.Codec {
	if dst == nil || src == nil {
		return nil
	}

	out := dst
	if dst.ClockRate == 0 {
		// Automatic output inherits the actual sample rate, not the RTP clock.
		rate, channels := src.SampleRate(), max(src.Channels, 1)
		switch dst.Name {
		case core.CodecFLAC:
			out = &core.Codec{
				Name:        core.CodecFLAC,
				ClockRate:   rate,
				Channels:    channels,
				PayloadType: core.PayloadTypeRAW,
			}
		case core.CodecAAC:
			out = aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, rate, channels, false))
		case core.CodecPCM, core.CodecPCML, core.CodecPCMA, core.CodecPCMU:
			out = dst.Clone()
			out.ClockRate = rate
			if out.Channels == 0 {
				out.Channels = channels
			}
		default:
			return nil
		}

		if !out.Match(dst) {
			return nil
		}
	}

	if CanTranscode(out, src) {
		return out
	}
	return nil
}

// FLACCodec resolves an automatic FLAC output for the source codec.
func FLACCodec(src *core.Codec) *core.Codec {
	return OutputCodec(&core.Codec{Name: core.CodecFLAC}, src)
}
