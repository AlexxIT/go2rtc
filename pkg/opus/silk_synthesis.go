package opus

import "math"

// silkSynthesis is the per-channel history for SILK frame reconstruction.
// Reset it when the SILK decoder is reset or its internal rate changes.
// The two histories differ: LTP rewhitening uses clipped output, whereas
// LPC synthesis uses the last unclipped samples.
type silkSynthesis struct {
	output [306]int16 // max pitch lag (288) + LPC order (16) + 2
	lpc    [16]float64
}

// synthesize reconstructs one 10 or 20 ms SILK frame at its internal rate
// (RFC 6716, section 4.2.7.9). dst and excitation have the same length;
// sampleRate is 8000, 12000 or 16000. A zero LTP denotes an unvoiced or
// inactive frame. interpolated is true only when the first two subframes
// use interpolated LPC coefficients.
//
// Synthesis need not be bit-exact. Work in PCM sample units rather than
// normalizing the prediction history by the current gain. This avoids
// rescaling the history every time the gain changes.
func (s *silkSynthesis) synthesize(dst []int16, excitation []int32, sampleRate int, gains [4]int32, first, second [16]int16, ltp silkLTP, interpolated bool) {
	n := sampleRate / 200 // samples per 5 ms subframe
	order := 10
	if sampleRate == 16000 {
		order = 16
	}

	const history = 306
	var output [history + 320]int16
	var lpc [16 + 320]float64
	var residual [290 + 320]float64
	copy(output[:history], s.output[:])
	copy(lpc[:16], s.lpc[:])

	for sub := 0; sub < len(dst)/n; sub++ {
		j := sub * n
		coeffs := first
		if sub >= 2 {
			coeffs = second
		}
		var a [16]float64
		for k := 0; k < order; k++ {
			a[k] = float64(coeffs[k]) / 4096
		}

		lag := ltp.lags[sub]
		var b [5]float64
		if lag != 0 {
			// Rewhiten the needed history with the current LPC filter.
			// If LPC changed halfway through the frame, use the clipped
			// output up to that boundary, without the initial LTP scaling.
			boundary, scale := 0, float64(ltp.scale)/16384
			if sub >= 2 && interpolated {
				boundary, scale = 2*n, 1
			}
			for i := j - lag - 2; i < j; i++ {
				var r float64
				if i < boundary {
					r = float64(output[history+i])
					for k := 0; k < order; k++ {
						r -= a[k] * float64(output[history+i-k-1])
					}
					r = scale * min(32768, max(-32768, r))
				} else {
					r = lpc[16+i]
					for k := 0; k < order; k++ {
						r -= a[k] * lpc[16+i-k-1]
					}
				}
				residual[290+i] = r
			}
			for k, v := range ltp.coeffs[sub] {
				b[k] = float64(v) / 128
			}
		}

		// Excitation is Q14 in pulse units; the Q16 gain converts it
		// to PCM units. LTP predicts the residual, LPC predicts output.
		gain := float64(gains[sub]) / (1 << 30)
		for i := j; i < j+n; i++ {
			r := float64(excitation[i]) * gain
			if lag != 0 {
				for k := range b {
					r += b[k] * residual[290+i-lag+2-k]
				}
			}
			residual[290+i] = r

			x := r
			for k := 0; k < order; k++ {
				x += a[k] * lpc[16+i-k-1]
			}
			lpc[16+i] = x
			dst[i] = int16(min(32767, max(-32768, math.Round(x))))
			output[history+i] = dst[i]
		}
	}

	copy(s.output[:], output[len(dst):history+len(dst)])
	copy(s.lpc[:], lpc[len(dst):16+len(dst)])
}
