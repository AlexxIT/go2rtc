package opus

import (
	"math"
	"math/bits"
)

// celtPrefilterState retains the unfiltered pre-emphasized samples. Unlike
// the decoder's recursive postfilter, the encoder reads only original samples.
type celtPrefilterState struct {
	history [2][celtPitchHistory]float32
	current celtPitchFilter
	enabled bool
}

// Search for a common pitch across channels without cancelling antiphase
// stereo. Restrict the search to voice pitches and favour shorter periods
// over their multiples. All lags are in 48 kHz samples.
func celtSearchPitch(x *[2][celtPitchHistory + 960]float32, n, channels, upsample int) celtPitchFilter {
	const start = celtPitchHistory
	stride := 4 * upsample
	var energy float64
	for c := 0; c < channels; c++ {
		for i := start; i < start+n; i += stride {
			v := float64(x[c][i])
			energy += v * v
		}
	}
	if energy < float64(n/stride*channels*64*64) {
		return celtPitchFilter{}
	}

	var best, correlation float64
	pitch := 0
	search := func(lag int) {
		var cross, delayed float64
		for c := 0; c < channels; c++ {
			for i := start; i < start+n; i += stride {
				a, b := float64(x[c][i]), float64(x[c][i-lag])
				cross += a * b
				delayed += b * b
			}
		}
		if cross <= 0 || delayed == 0 {
			return
		}
		// Also reject a large mismatch in amplitude, e.g. an onset.
		r := 2 * cross / (energy + delayed)
		score := r * (1 - float64(lag)/8000)
		if score > best {
			best, correlation, pitch = score, r, lag
		}
	}
	for lag := (80 + stride - 1) / stride * stride; lag <= 800; lag += stride {
		search(lag)
	}
	if pitch == 0 {
		return celtPitchFilter{}
	}
	lo, hi := pitch-stride+upsample, pitch+stride-upsample
	for lag := max(lo, (80+upsample-1)/upsample*upsample); lag <= min(hi, 800); lag += upsample {
		search(lag)
	}
	if correlation < .85 {
		return celtPitchFilter{}
	}
	gain := int(math.Round(.55 * correlation / .09375))
	return celtPitchFilter{pitch: pitch, gain: gain}
}

func (s *celtPrefilterState) filter(x *[2][960]float32, n, channels, upsample int, allow bool) celtPitchFilter {
	if !s.enabled {
		return celtPitchFilter{}
	}
	var work [2][celtPitchHistory + 960]float32
	for c := 0; c < channels; c++ {
		copy(work[c][:], s.history[c][:])
		copy(work[c][celtPitchHistory:], x[c][:n])
	}
	var next celtPitchFilter
	if allow {
		next = celtSearchPitch(&work, n, channels, upsample)
	}
	for c := 0; c < channels; c++ {
		for i := 0; i < n; i++ {
			j := celtPitchHistory + i
			v := next.contribution(work[c][:], j)
			if s.current != next && i < celtOverlap {
				w := celtWindow[i] * celtWindow[i]
				v = (1-w)*s.current.contribution(work[c][:], j) + w*v
			}
			x[c][i] -= v
		}
		copy(s.history[c][:], work[c][n:n+celtPitchHistory])
	}
	s.current = next
	return next
}

func encodeCELTPitch(e *rangeEncoder, p celtPitchFilter) {
	if e.tell()+16 > len(e.data)*8 {
		return
	}
	e.encodeBit(p.gain != 0, 1)
	if p.gain == 0 {
		return
	}
	octave := bits.Len(uint(p.pitch+1)) - 5
	e.encodeUint(uint32(octave), 6)
	e.rawBits(uint32(p.pitch+1-(16<<octave)), 4+octave)
	e.rawBits(uint32(p.gain-1), 3)
	if e.tell()+2 <= len(e.data)*8 {
		e.encodeICDF(p.tapset, []uint8{2, 1, 0}, 2)
	}
}
