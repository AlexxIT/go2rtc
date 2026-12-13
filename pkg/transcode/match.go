package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// MatchMedia matches media in either direction and prefers copying over
// transcoding within this pair of media. It returns codec pointers in the
// original argument order, regardless of which side is the destination.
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
	// Copy-compatible formats always win. Otherwise keep the best supported
	// conversion while searching for an exact match in a single pass.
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

const (
	scoreIncompatible = 0
	scoreCopy         = 13
)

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

// matchScore ranks a pair of audio codecs: zero means incompatible,
// scoreCopy means no conversion, and intermediate scores rank conversions.
func matchScore(dst, src *core.Codec, same bool) int {
	if canCopy(dst, src, same) {
		return scoreCopy
	}

	dst = OutputCodec(dst, src)
	if dst == nil {
		return scoreIncompatible
	}

	// Rank the actual output format, not a wildcard request. Decoding
	// G.722 and AAC-LC produces 16-bit samples; encoding to FLAC preserves
	// those samples, while encoding to G.722 or AAC is lossy.
	srcWidth := pcm.BytesPerSample(src)
	dstWidth := pcm.BytesPerSample(dst)
	if src.Name == core.CodecG722 || src.Name == core.CodecAAC {
		srcWidth = 2
	}
	if dst.Name == core.CodecFLAC {
		dstWidth = 2
	}

	// Prefer cheap conversions, then AAC decoding, then AAC encoding.
	score := 9
	switch {
	case dst.Name == core.CodecAAC:
		score = 1
	case src.Name == core.CodecAAC:
		score = 5
	}

	// Preserving sample width takes precedence over preserving the rate.
	if dstWidth != 0 && dstWidth == srcWidth {
		score += 2
	}
	if dst.SampleRate() == src.SampleRate() {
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
