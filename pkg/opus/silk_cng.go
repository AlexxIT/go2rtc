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

// silkCNG estimates background noise from inactive SILK frames. Its
// synthesis state is separate from the speech predictor (silk/CNG.c).
type silkCNG struct {
	lsf        [16]int32
	excitation [320]int32
	lpc        [16]int32 // Q14 synthesis history
	gain       int32     // Q16 smoothed gain
	seed       uint32
}

func (c *silkCNG) decoded(lsf []int32, exc []int32, rate, signal int, gains [4]int32) {
	clear(c.lpc[:])
	if signal != silkInactive {
		return
	}
	if c.gain == 0 {
		// Initialize with evenly spaced line spectral frequencies.
		step := int32(32767 / (len(lsf) + 1))
		for i := range lsf {
			c.lsf[i] = int32(i+1) * step
		}
		c.seed = 3176576
	}
	for i, v := range lsf {
		c.lsf[i] += (v - c.lsf[i]) * 16348 >> 16
	}
	n := rate / 200
	subframes := len(exc) / n
	peak := 0
	for i, gain := range gains[:subframes] {
		if gain > gains[peak] {
			peak = i
		}
		// Smooth the background gain, adapting more rapidly to decreases.
		c.gain += int32((int64(gain) - int64(c.gain)) * 4634 >> 16)
		if int64(c.gain)*46396>>16 > int64(gain) {
			c.gain = gain
		}
	}
	copy(c.excitation[n:len(exc)], c.excitation[:len(exc)-n])
	copy(c.excitation[:n], exc[peak*n:(peak+1)*n])
}

func (c *silkCNG) conceal(dst []int16, order int, random, gain int32) {
	if c.gain == 0 {
		return
	}
	// Only fill the missing noise energy. PLC already contributes random
	// excitation, so adding the entire estimated noise floor would be too loud.
	noise := float64(random) * float64(gain) / 16384
	target := float64(c.gain)
	level := int32(math.Sqrt(max(0, target*target-2*noise*noise)))
	a := silkLSFToLPC(c.lsf[:order])
	mask := uint32(255)
	for mask > uint32(len(dst)) {
		mask >>= 1
	}
	var history [16 + 320]int32
	copy(history[:16], c.lpc[:])
	for i, v := range dst {
		c.seed = c.seed*196314165 + 907633515
		excitation := c.excitation[c.seed>>24&mask]
		x := silkSynthesisSaturate(int64(excitation) + int64(silkLPCPrediction(history[i:i+16], a[:order])))
		history[16+i] = x
		dst[i] = int16(min(32767, max(-32768, int32(v)+int32(silkSynthesisPCM(x, level)))))
	}
	copy(c.lpc[:], history[len(dst):])
}
