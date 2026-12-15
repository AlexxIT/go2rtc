package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

const celtPLCOrder = 24

// Estimate a common pitch from the pre-emphasized, postfiltered synthesis
// history, independently of the requested PCM output rate and layout.
func (s *celtDecoder) findPLCPitch() int {
	// Use the shared periodicity check to avoid pitch synthesis on noise.
	const frames = 1440
	var pcm [frames * 2]int16
	for c := 0; c < s.channels; c++ {
		var memory float32
		for i, v := range s.filter.history[c][celtDecodeHistory-frames:] {
			v += memory
			memory = .85 * v
			pcm[i*s.channels+c] = int16(max(-32768, min(32767, math.RoundToEven(float64(v)))))
		}
	}
	pitch := plcPitch(pcm[:frames*s.channels], 48000, s.channels)
	if pitch == 0 {
		return 0
	}

	// Downsample and whiten the common waveform before searching for the
	// repetition in the excitation domain. Fall back to the per-channel
	// correlation when opposite-phase channels cancel the common waveform.
	var lp [celtDecodeHistory / 2]float32
	for c := 0; c < s.channels; c++ {
		x := &s.filter.history[c]
		lp[0] += .5*x[0] + .25*x[1]
		for i := 1; i < len(lp); i++ {
			lp[i] += .5*x[2*i] + .25*(x[2*i-1]+x[2*i+1])
		}
	}
	var a [4]float64
	celtPLCLevinson(lp[:], a[:])
	var residual [len(lp)]float64
	var prev float64
	for i, x := range lp {
		v := float64(x)
		g := .9
		for j := 0; j < min(i, len(a)); j++ {
			v -= a[j] * g * float64(lp[i-1-j])
			g *= .9
		}
		residual[i] = v + .8*prev
		prev = v
	}
	// The reference CELT pitch range is 100..720 samples at 48 kHz.
	const start = 360
	var best [2]int
	var scores [2]float64
	search := func(lag, stride int) (cross, score float64) {
		energy := 1.0
		for i := start; i < len(residual); i += stride {
			x, y := residual[i], residual[i-lag]
			cross += x * y
			energy += y * y
		}
		if cross > 0 {
			score = cross * cross / energy
		}
		return
	}
	for lag := 360; lag > 50; lag -= 2 {
		_, score := search(lag, 2)
		if score > scores[0] {
			best[1], scores[1] = best[0], scores[0]
			best[0], scores[0] = lag, score
		} else if score > scores[1] {
			best[1], scores[1] = lag, score
		}
	}
	if scores[0] == 0 {
		return pitch
	}
	var peak float64
	var lag int
	for i := 360; i > 50; i-- {
		if (i < best[0]-2 || i > best[0]+2) && (i < best[1]-2 || i > best[1]+2) {
			continue
		}
		_, score := search(i, 1)
		if score > peak {
			lag, peak = i, score
		}
	}
	if lag == 0 {
		return pitch
	}
	// Refine an odd lag from its neighboring half-rate correlations.
	offset := 0
	if lag > 51 && lag < 360 {
		a, _ := search(lag+1, 1)
		b, _ := search(lag, 1)
		c, _ := search(lag-1, 1)
		if c-a > .7*(b-a) {
			offset = 1
		} else if a-c > .7*(b-c) {
			offset = -1
		}
	}
	return 2*lag + offset
}

// Fit a stable LPC filter to the decoded waveform. A noise floor and
// lag window limit the gain of the extrapolation on nearly pure tones.
func celtPLCLPC(x []float32) (a [celtPLCOrder]float64) {
	var windowed [celtPitchHistory]float32
	copy(windowed[:], x)
	for i := 0; i < celtOverlap; i++ {
		windowed[i] *= celtWindow[i]
		windowed[len(x)-1-i] *= celtWindow[i]
	}
	celtPLCLevinson(windowed[:len(x)], a[:])
	return
}

func celtPLCLevinson(x []float32, a []float64) {
	var r [celtPLCOrder + 1]float64
	for lag := range r[:len(a)+1] {
		for i := lag; i < len(x); i++ {
			r[lag] += float64(x[i]) * float64(x[i-lag])
		}
		r[lag] *= 1 - .000064*float64(lag*lag)
	}
	err := r[0]*1.0001 + 1
	for i := range a {
		v := r[i+1]
		for j := 0; j < i; j++ {
			v -= a[j] * r[i-j]
		}
		k := max(-.99, min(.99, v/err))
		var prev [celtPLCOrder]float64
		copy(prev[:], a)
		for j := 0; j < i; j++ {
			a[j] = prev[j] - k*prev[i-1-j]
		}
		a[i] = k
		err *= 1 - k*k
	}
}

// Extrapolate periodic LPC excitation and synthesize the waveform. The
// additional overlap is folded for the next inverse MDCT, after removing
// the pitch postfilter that will be reapplied by the normal decoder.
func (s *celtDecoder) concealPitch(f celtFrame, dst []int16) {
	n, pitch := f.samples(), s.plcPitch
	for c := 0; c < f.channels; c++ {
		var work [celtDecodeHistory + 960 + celtOverlap]float32
		copy(work[:], s.filter.history[c][:])
		history := work[:celtDecodeHistory]
		if s.lossDuration == 0 {
			s.plcLPC[c] = celtPLCLPC(history[len(history)-celtPitchHistory:])
		}
		a := &s.plcLPC[c]
		var excitation [celtPitchHistory]float64
		start := len(history) - len(excitation)
		for i := range excitation {
			v := float64(history[start+i])
			for j, coef := range a {
				v -= coef * float64(history[start+i-1-j])
			}
			excitation[i] = v
		}
		// Estimate decay from two recent segments, at most one pitch apart.
		length := min(pitch, len(excitation)/2)
		var e1, e2 float64 = 1, 1
		for i := len(excitation) - length; i < len(excitation); i++ {
			e1 += excitation[i] * excitation[i]
			e2 += excitation[i-length] * excitation[i-length]
		}
		decay := math.Sqrt(min(1, e1/e2))
		gain := decay
		if s.lossDuration != 0 {
			gain *= .8
		}
		var expected, actual float64
		for i := 0; i < n+celtOverlap; i++ {
			if i != 0 && i%pitch == 0 {
				gain *= decay
			}
			j := celtDecodeHistory + i
			k := len(excitation) - pitch + i%pitch
			v := gain * excitation[k]
			for l, coef := range a {
				v += coef * float64(work[j-1-l])
			}
			work[j] = float32(v)
			expected += float64(history[start+k]) * float64(history[start+k])
			actual += v * v
		}
		out := work[celtDecodeHistory : celtDecodeHistory+n+celtOverlap]
		if !(actual <= 5*expected) {
			clear(out)
		} else if actual > expected {
			gain := float32(math.Sqrt((expected + 1) / (actual + 1)))
			for i := range out {
				g := gain
				if i < celtOverlap {
					g = 1 - celtWindow[i]*(1-gain)
				}
				out[i] *= g
			}
		}
		// Fold the predicted continuation in the prefiltered domain.
		var overlap [celtOverlap]float32
		for i := range overlap {
			j := celtDecodeHistory + n + i
			overlap[i] = work[j] - s.filter.current.contribution(work[:], j)
		}
		for i := range s.mdct.tail[c] {
			j := celtOverlap - 1 - i
			s.mdct.tail[c][i] = celtWindow[i]*overlap[j] + celtWindow[j]*overlap[i]
		}
		s.filter.writeChannel(work[:celtDecodeHistory+n], c, f.channels, dst, nil)
	}
	s.lossDuration = min(10000, s.lossDuration+(1<<f.lm))
}
