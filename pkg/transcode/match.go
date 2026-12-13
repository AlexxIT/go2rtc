package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// MatchMedia selects compatible codecs in either direction, preferring to
// preserve audio bandwidth. It returns codec pointers in the original
// argument order, regardless of which side is the destination.
// Only a sendonly audio media may opt in to conversion.
func MatchMedia(a, b *core.Media) (*core.Codec, *core.Codec) {
	// Leave video and other non-audio negotiation unchanged.
	if a.Kind != core.KindAudio || b.Kind != core.KindAudio {
		return a.MatchMedia(b)
	}

	// Stream negotiation may start from either side. Identify the
	// destination before checking whether it supports conversion.
	reverse := a.Direction == core.DirectionSendonly && b.Direction == core.DirectionRecvonly && a.AllowTranscode
	forward := a.Direction == core.DirectionRecvonly && b.Direction == core.DirectionSendonly && b.AllowTranscode
	if !reverse && !forward {
		return a.MatchMedia(b)
	}

	return matchCodecs(a.Codecs, b.Codecs, reverse)
}

// Keep the original argument order for wildcard matches and equal scores.
func matchCodecs(a, b []*core.Codec, reverse bool) (*core.Codec, *core.Codec) {
	// Keep the highest score unless a wildcard or copy-only match wins.
	var bestA, bestB *core.Codec
	var bestScore int

	for _, ac := range a {
		for _, bc := range b {
			dst, src := bc, ac
			if reverse {
				dst, src = ac, bc
			}

			score := matchScore(dst, src, ac.Match(bc))
			if score == scoreCopy {
				return ac, bc
			}

			// Keep the advertised codec order when the scores are equal.
			if score > bestScore {
				bestA, bestB = ac, bc
				bestScore = score
			}
		}
	}

	return bestA, bestB
}

// CanCopy reports whether the source matches the requested output format
// without reencoding. An unspecified output rate acts as a capability.
func CanCopy(dst, src *core.Codec) bool {
	if dst == nil || src == nil {
		return false
	}
	return canCopy(dst, src, src.Match(dst))
}

// Keep the original argument order of Codec.Match during media negotiation
// because capability queries (including backchannel probes) are asymmetric.
func canCopy(dst, src *core.Codec, same bool) bool {
	// Concrete formats must match the sample rate and channel count.
	// AAC also needs a compatible configuration.
	if (pcm.BytesPerRTPTick(dst) != 0 || dst.Name == core.CodecAAC) && dst.ClockRate != 0 && src.ClockRate != 0 {
		return SameFormat(dst, src)
	}

	// AAC output capabilities may be matched in either argument order.
	if dst.Name == core.CodecAAC && dst.ClockRate == 0 && src.Match(dst) {
		return true
	}

	// An unspecified FLAC format requests encoding, not native FLAC copy.
	return same && !(dst.Name == core.CodecFLAC && dst.ClockRate == 0)
}

const (
	scoreIncompatible = 0
	scoreCopy         = 1 << 30 // wildcard or copy-only match
)

// matchScore ranks compatible formats by preserved sample rate, then by
// encoding cost, resampling and channel conversion.
func matchScore(dst, src *core.Codec, same bool) int {
	copyCodec := canCopy(dst, src, same)

	if copyCodec {
		// Preserve passthrough for wildcard requests and codecs
		// that are not supported by the native transcoder.
		if src.ClockRate == 0 || dst.ClockRate == 0 || !canDecode(src) {
			return scoreCopy
		}
	} else {
		dst = OutputCodec(dst, src)
		if dst == nil {
			return scoreIncompatible
		}
	}

	srcRate, dstRate := src.SampleRate(), dst.SampleRate()

	// Prefer preserving the highest audio bandwidth.
	score := int(min(srcRate, dstRate)) * 16

	// Prefer copying and avoid additional lossy encoding.
	switch {
	case copyCodec:
		score += 12
	case dst.Name == core.CodecPCM,
		dst.Name == core.CodecPCML,
		dst.Name == core.CodecFLAC:
		score += 8
	case dst.Name != core.CodecAAC:
		score += 4
	}

	// Avoid unnecessary resampling.
	if srcRate == dstRate {
		score += 2
	}

	// Avoid unnecessary channel conversion.
	if max(src.Channels, 1) == max(dst.Channels, 1) {
		score++
	}

	return score
}

// MatchCodec matches an input track against a destination media, for example
// when restoring a backchannel after reconnect.
func MatchCodec(media *core.Media, src *core.Codec) *core.Codec {
	if media.Kind != core.KindAudio || !media.AllowTranscode || media.Direction != core.DirectionSendonly {
		return media.MatchCodec(src)
	}

	// The input is already selected. Use the same ranking as MatchMedia.
	codec, _ := matchCodecs(media.Codecs, []*core.Codec{src}, true)
	return codec
}
