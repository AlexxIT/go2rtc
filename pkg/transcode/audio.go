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

	// Copy-compatible formats always win. Otherwise keep the best supported
	// conversion while searching for an exact match in a single pass.
	var bestA, bestB *core.Codec
	var bestScore int

	for _, ac := range a.Codecs {
		for _, bc := range b.Codecs {
			dst, src := bc, ac
			if reverse {
				dst, src = ac, bc
			}
			if pcm.BytesPerSample(dst) != 0 && dst.ClockRate != 0 && src.ClockRate != 0 {
				// A concrete PCM destination uses zero channels for mono,
				// not as a wildcard for stereo. Unknown rates retain the
				// legacy matching rules (e.g. microphone probe queries).
				if pcm.SameFormat(dst, src) {
					return ac, bc
				}
			} else if ac.Match(bc) {
				return ac, bc
			}

			if !pcm.CanTranscode(dst, src) {
				continue
			}

			// Preserving sample width takes precedence over preserving the rate.
			// A nonzero score distinguishes a valid conversion from no match.
			score := 1
			if pcm.BytesPerSample(dst) == pcm.BytesPerSample(src) {
				score += 2
			}
			if dst.ClockRate == src.ClockRate {
				score++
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

// MatchCodec matches an input track against a destination media, for example
// when restoring a backchannel after reconnect.
func MatchCodec(media *core.Media, src *core.Codec) *core.Codec {
	if !media.AllowTranscode || media.Direction != core.DirectionSendonly {
		return media.MatchCodec(src)
	}
	// The input is already selected, so reuse MatchMedia with one codec
	// instead of maintaining a second set of conversion rules.
	codec, _ := MatchMedia(media, &core.Media{
		Kind: media.Kind, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{src},
	})
	return codec
}
