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

import "math"

// silkPLC retains the parameters of the last coded SILK frame. Unlike
// output PCM extrapolation, concealment advances the actual LPC/LTP history.
// Based on libopus silk/PLC.c.
type silkPLC struct {
	noise    [128]int32 // Q14 excitation from the lower-energy tail
	lpc      [16]int16  // Q12, bandwidth expanded on each lost frame
	pitch    int32      // Q8 samples
	harmonic int32      // Q14 pitch prediction gain
	random   int32      // Q14 excitation gain
	seed     uint32
	lost     int
	energy   int64 // energy of the last concealed frame, for recovery fade
}

func (p *silkPLC) decoded(pcm []int16, exc []int32, rate, signal int, gains [4]int32, a [16]int16, ltp silkLTP) {
	if p.lost != 0 {
		// Glue the output to the concealed energy without changing the
		// unscaled prediction history retained by silkSynthesis.
		energy := silkPLCEnergy(pcm)
		if energy > p.energy {
			gain := math.Sqrt(float64(p.energy) / float64(energy))
			step := 4 * (1 - gain) / float64(len(pcm))
			for i := 0; i < len(pcm) && gain < 1; i++ {
				pcm[i] = int16(float64(pcm[i]) * gain)
				gain += step
			}
		}
	}
	p.lost = 0
	p.lpc = a
	n := rate / 200
	subs := len(exc) / n
	p.pitch = int32(rate*18/1000) << 8
	p.harmonic, p.random = 0, 16384
	if signal == silkVoiced {
		// Choose the strongest pitch pulse among the trailing subframes.
		for j := 0; j < subs && j*n < ltp.lags[subs-1]; j++ {
			i := subs - 1 - j
			var gain int32
			for _, v := range ltp.coeffs[i] {
				gain += int32(v) << 7
			}
			if gain > p.harmonic {
				p.harmonic, p.pitch = gain, int32(ltp.lags[i])<<8
			}
		}
		p.harmonic = min(15565, max(11469, p.harmonic))
		p.random = max(3277, 16384-p.harmonic) * ltp.scale >> 14
	}

	// Use the last two subframes' scaled excitation to select a quieter
	// noise source. A short frame is zero padded rather than reading stale
	// excitation beyond the coded interval.
	var energy [2]int64
	for j := 0; j < 2; j++ {
		i := subs - 2 + j
		for _, x := range exc[i*n : (i+1)*n] {
			v := int64(silkSynthesisPCM(x, gains[i]))
			energy[j] += v * v
		}
	}
	end := len(exc)
	if energy[0] < energy[1] {
		end -= n
	}
	clear(p.noise[:])
	copy(p.noise[:], exc[max(0, end-128):])
}

// conceal synthesizes one missing 10 or 20 ms internal SILK frame.
// Work in the same gain-normalized Q14 domain as normal decoding.
func (s *silkChannel) conceal(dst []int16, rate int) {
	p, h := &s.plc, &s.synthesis
	order := 10
	if rate == 16000 {
		order = 16
	}
	// Bandwidth expansion reduces LPC ringing as the loss continues.
	silkPLCExpand(p.lpc[:order], 64881)
	lag := int((p.pitch + 128) >> 8)
	if h.gain == 0 || lag < rate/500 || lag > rate*18/1000 {
		clear(dst)
		return
	}
	const history = 306
	var residual [history + 320]int32
	// Rewhiten the clipped PCM using the expanded LPC filter, without
	// the LTP scaling applied to independently coded regular frames.
	inv := min(int64(1<<30-1), (int64(1)<<46)/int64(h.gain))
	for i := history - lag - 2; i < history; i++ {
		r := int64(h.output[i]) << 12
		for k, a := range p.lpc[:order] {
			r -= int64(a) * int64(h.output[i-k-1])
		}
		r = min(32767, max(-32768, (r+2048)>>12))
		residual[i] = int32(inv * r >> 16)
	}
	var lpc [16 + 320]int32
	copy(lpc[:16], h.lpc[:])
	harmDecay, randDecay := int32(32440), int32(32440)
	if s.signal == silkVoiced {
		randDecay = 31130
	}
	if p.lost == 0 && s.signal != silkVoiced {
		// Strong LPC filters amplify random excitation; attenuate it faster.
		invGain := silkLPCInverseGain(p.lpc[:order])
		randDecay = int32(int64(randDecay) * (min(1<<27, max(1<<22, invGain)) << 3) >> 30)
	}
	if p.lost > 0 {
		harmDecay, randDecay = 31130, 29491
		if s.signal == silkVoiced {
			randDecay = 26214
		}
	}
	n := rate / 200
	for j := 0; j < len(dst); j += n {
		for i := j; i < j+n; i++ {
			p.seed = p.seed*196314165 + 907633515
			noise := p.noise[p.seed>>25]
			// Single-tap pitch prediction plus randomized excitation.
			pred := int64(2) + (int64(residual[history+i-lag]) * int64(p.harmonic) >> 16)
			pred += int64(noise) * int64(p.random) >> 16
			r := silkSynthesisSaturate(pred << 2)
			residual[history+i] = r
			x := silkSynthesisSaturate(int64(r) + int64(silkLPCPrediction(lpc[i:i+16], p.lpc[:order])))
			lpc[16+i] = x
			dst[i] = silkSynthesisPCM(x, h.gain)
		}
		p.harmonic = p.harmonic * harmDecay >> 15
		p.random = p.random * randDecay >> 15
		p.pitch = min(int32(rate*18/1000)<<8, p.pitch+(p.pitch*655>>16))
		lag = int((p.pitch + 128) >> 8)
	}
	copy(h.lpc[:], lpc[len(dst):])
	n = min(len(dst), len(h.output))
	copy(h.output[:], h.output[n:])
	copy(h.output[len(h.output)-n:], dst[len(dst)-n:])
	// Add comfort noise only to the output, not to the speech history.
	s.cng.conceal(dst, order, p.random, h.gain)
	p.lost++
	p.energy = silkPLCEnergy(dst)
}

func silkPLCEnergy(pcm []int16) (energy int64) {
	for _, x := range pcm {
		v := int64(x)
		energy += v * v
	}
	return
}

func silkPLCExpand(a []int16, chirp int64) {
	factor := chirp
	for i := range a {
		a[i] = int16((int64(a[i])*factor + 32768) >> 16)
		factor = (factor*chirp + 32768) >> 16
	}
}

// concealSILK advances native SILK prediction, stereo mixing and the 48 kHz
// resampler. In Hybrid mode, also conceal the missing CELT high band.
// A gap may contain several internal 20 ms frames and a 10 ms tail.
func (d *Decoder) concealSILK(dst []int16) {
	s := &d.silk
	rate, channels := s.rate, s.count
	for len(dst) != 0 {
		ms := min(20, len(dst)/(48*channels))
		n := rate * ms / 1000
		var mid, side [320]int16
		var native [640]int16
		for c, pcm := range [][]int16{mid[:n], side[:n]}[:channels] {
			if s.channels[c].valid {
				s.channels[c].conceal(pcm, rate)
			}
		}
		s.stereo.unmix(native[:n*channels], mid[:n], side[:n], s.stereo.weights, rate, channels)
		out := dst[:48*ms*channels]
		for c := 0; c < channels; c++ {
			d.resampler[c].processRate(out[c:], native[c:n*channels], channels, rate)
		}
		if d.mode == "hybrid" {
			f := celtFrame{lm: 2, start: 17, end: d.celt.end, channels: channels}
			if ms == 20 {
				f.lm = 3
			}
			d.celt.concealNoise(f, out, out)
		}
		dst = dst[len(out):]
	}
	d.finalRange = 0
}
