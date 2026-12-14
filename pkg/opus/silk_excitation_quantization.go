package opus

import "math"

// estimateSILKResidualRMS estimates the prediction residual in Q16 for
// each 5 ms subframe. It is independent of the quantization step.
func estimateSILKResidualRMS(src *[320]int16, state *silkSynthesis, lpc [16]int16) (rms [4]float64) {
	var input [16 + 320]int16
	copy(input[:16], state.output[len(state.output)-16:])
	copy(input[16:], src[:])

	for sub := range rms {
		var energy float64
		for i := sub * 80; i < (sub+1)*80; i++ {
			r := int64(input[16+i]) << 12
			for k, a := range lpc {
				r -= int64(input[15+i-k]) * int64(a)
			}
			energy += float64(r) * float64(r)
		}
		rms[sub] = math.Sqrt(energy/80) * 16 // Q12 -> Q16
	}
	return
}

// silkTargetGains scales the residual estimate by the desired RMS in pulse
// units. A smaller pulseRMS increases the step and generally saves bits.
func silkTargetGains(rms [4]float64, pulseRMS float64) (target [4]int32) {
	for i, v := range rms {
		target[i] = int32(min(float64(silkGainQ16(63)), max(float64(silkGainQ16(0)), v/pulseRMS)))
	}
	return
}

// quantizeSILKExcitation generates pulses for an unvoiced WB/20 ms frame.
// Predict from reconstructed samples, not the original PCM, so the encoder
// and decoder histories stay in sync. The caller commits the synthesis
// state only once the final packet has been encoded successfully.
func quantizeSILKExcitation(src *[320]int16, state *silkSynthesis, lpc [16]int16, gains [4]int32, seed uint32, offset int, deadzone int64) (pulses, pcm [320]int16) {
	var history [16 + 320]int32
	copy(history[:16], state.lpc[:])
	previous := state.gain
	qoffset := [2]int32{100 << 4, 240 << 4}[offset]

	for sub, gain := range gains {
		j := sub * 80
		if previous != 0 && previous != gain {
			silkScaleLPC(history[j:j+16], (int64(previous)<<16)/int64(gain))
		}
		previous = gain

		for i := j; i < j+80; i++ {
			pred := silkLPCPrediction(history[i:i+16], lpc[:])
			// Invert the synthesis gain to express the target in Q14.
			r := (int64(src[i])<<24)/int64(gain>>6) - int64(pred)
			seed = seed*196314165 + 907633515
			if seed>>31 != 0 {
				r = -r
			}
			p := silkNearestPulse(r, qoffset)
			// Widen the zero region when gain alone cannot meet the bit budget.
			if v := r - int64(qoffset); max(v, -v) < deadzone {
				p = 0
			}
			v := silkPulseQ14(p, qoffset)
			if seed>>31 != 0 {
				v = -v
			}
			seed += uint32(int32(p))

			pulses[i] = p
			x := silkSynthesisSaturate(int64(pred) + int64(v))
			history[16+i] = x
			pcm[i] = silkSynthesisPCM(x, gain)
		}
	}
	return
}

// Select the closest reconstruction level. The interval around zero is
// smaller than the spacing between nonzero pulses. Limit the amplitude
// to the simple encoder's pulse range, not the decoder's wider range.
func silkNearestPulse(target int64, offset int32) int16 {
	r := target - int64(offset)
	magnitude := max(r, -r)
	if 2*magnitude <= (1<<14)-(80<<4) {
		return 0
	}
	p := int16(min(127, (magnitude+(80<<4)+(1<<13))>>14))
	if r < 0 {
		return -p
	}
	return p
}
