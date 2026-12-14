// Copyright (c) 2006-2011, Skype Limited. All rights reserved.
//
// Redistribution and use in source and binary forms, with or without
// modification, are permitted provided that the following conditions are met:
// - Redistributions of source code must retain the above copyright notice,
//   this list of conditions and the following disclaimer.
// - Redistributions in binary form must reproduce the above copyright notice,
//   this list of conditions and the following disclaimer in the documentation
//   and/or other materials provided with the distribution.
// - Neither the name of Internet Society, IETF or IETF Trust, nor the names
//   of specific contributors, may be used to endorse or promote products
//   derived from this software without specific prior written permission.
// THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
// AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
// IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
// ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS BE
// LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
// CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
// SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
// INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
// CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
// ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
// POSSIBILITY OF SUCH DAMAGE.

package opus

// silkSynthesis is the per-channel history for SILK frame reconstruction.
// Reset it when the SILK decoder is reset or its internal rate changes.
// LTP rewhitening uses clipped PCM; LPC retains Q14 state normalized by
// the previous subframe gain, without clipping it to the PCM range.
type silkSynthesis struct {
	output [306]int16 // max pitch lag (288) + LPC order (16) + 2
	lpc    [16]int32
	gain   int32
}

// synthesize reconstructs one 10 or 20 ms SILK frame (RFC 6716, section
// 4.2.7.9). Use the fixed-point synthesis arithmetic of libopus's
// silk/decode_core.c: rounding differences in a floating-point synthesis
// can accumulate significantly on strongly periodic voiced signals.
func (s *silkSynthesis) synthesize(dst []int16, excitation []int32, sampleRate int, gains [4]int32, first, second [16]int16, ltp silkLTP, interpolated bool) {
	n := sampleRate / 200 // samples per 5 ms subframe
	order := 10
	if sampleRate == 16000 {
		order = 16
	}

	const history = 306
	var output [history + 320]int16
	var lpc [16 + 320]int32
	var residual [290 + 320]int32 // Q15
	copy(output[:history], s.output[:])
	copy(lpc[:16], s.lpc[:])

	for sub := 0; sub < len(dst)/n; sub++ {
		j := sub * n
		a := first
		if sub >= 2 {
			a = second
		}

		// The prediction history is normalized by the current gain. Use
		// direct division rather than the reference's reciprocal approximation.
		gain := gains[sub]
		adj := int64(65536)
		if s.gain != 0 && s.gain != gain {
			adj = (int64(s.gain) << 16) / int64(gain)
			silkScaleLPC(lpc[j:j+16], adj)
		}
		s.gain = gain

		lag := ltp.lags[sub]
		if lag != 0 {
			if sub == 0 || sub == 2 && interpolated {
				// Rewhiten clipped output at LPC boundaries. Initial LTP
				// scaling applies only at the beginning of the SILK frame.
				inv := (int64(1) << 47) / int64(gain)
				if sub == 0 {
					inv = (inv * int64(ltp.scale) >> 16) << 2
				}
				for i := j - lag - 2; i < j; i++ {
					r := int64(output[history+i]) << 12
					for k := 0; k < order; k++ {
						r -= int64(a[k]) * int64(output[history+i-k-1])
					}
					r = min(32767, max(-32768, (r+2048)>>12))
					residual[290+i] = int32(inv * r >> 16)
				}
			} else if adj != 65536 {
				// Between LPC boundaries, retain the previous residuals
				// and adjust them for the new gain.
				for i := j - lag - 2; i < j; i++ {
					residual[290+i] = int32(int64(residual[290+i]) * adj >> 16)
				}
			}
		}

		for i := j; i < j+n; i++ {
			r := excitation[i] // Q14
			if lag != 0 {
				pred := int32(2) // compensate for rounding towards -infinity
				for k, b := range ltp.coeffs[sub] {
					pred += int32(int64(residual[290+i-lag+2-k]) * int64(b) >> 9) // Q13
				}
				r += pred << 1
				residual[290+i] = r << 1
			}

			pred := silkLPCPrediction(lpc[i:i+16], a[:order])
			x := silkSynthesisSaturate(int64(r) + int64(pred))
			lpc[16+i] = x

			dst[i] = silkSynthesisPCM(x, gain)
			output[history+i] = dst[i]
		}
	}

	copy(s.output[:], output[len(dst):history+len(dst)])
	copy(s.lpc[:], lpc[len(dst):16+len(dst)])
}

func silkSynthesisSaturate(v int64) int32 {
	return int32(min(1<<31-1, max(-1<<31, v)))
}

// Both encoder and decoder use the same normalized LPC history and rounding.
func silkScaleLPC(history []int32, adj int64) {
	for i, v := range history {
		history[i] = int32(int64(v) * adj >> 16)
	}
}

func silkLPCPrediction(history []int32, a []int16) int32 {
	pred := int32(len(a) / 2) // compensate for rounding towards -infinity
	for k, v := range a {
		pred += int32(int64(history[len(history)-1-k]) * int64(v) >> 16) // Q10
	}
	return silkSynthesisSaturate(int64(pred) << 4)
}

func silkSynthesisPCM(x, gain int32) int16 {
	pcm := ((int64(x) * int64(gain>>6) >> 16) + 128) >> 8
	return int16(min(32767, max(-32768, pcm)))
}
