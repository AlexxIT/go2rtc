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

// The SILK decoder's 8/12/16-to-48 kHz resampler (libopus silk/resampler*).
// Rate-specific input delay aligns the SILK and CELT layers. The two
// three-section allpass branches first upsample the input rate; an eight-tap
// fractional FIR then produces the 48 kHz output.
type silkResampler48 struct {
	delay [7]int16
	iir   [2][3]int32
	fir   [8]int16
}

var silkUpsampleCoefficients = [2][3]int32{
	{1746, 14986, 39083},
	{6854, 25769, 55542},
}

// The second half of each FIR uses the complementary fractional phase.
var silkResampleCoefficients = [12][4]int32{
	{189, -600, 617, 30567},
	{117, -159, -1070, 29704},
	{52, 221, -2392, 28276},
	{-4, 529, -3350, 26341},
	{-48, 758, -3956, 23973},
	{-80, 905, -4235, 21254},
	{-99, 972, -4222, 18278},
	{-107, 967, -3957, 15143},
	{-103, 896, -3487, 11950},
	{-91, 773, -2865, 8798},
	{-71, 611, -2143, 5784},
	{-46, 425, -1375, 2996},
}

func (s *silkResampler48) process(dst, src []int16, stride int) {
	s.processRate(dst, src, stride, 16000)
}

// src contains a complete frame of one interleaved channel.
func (s *silkResampler48) processRate(dst, src []int16, stride, rate int) {
	n := (len(src) + stride - 1) / stride
	ratio := 48000 / rate
	delay := [...]int{0, 4, 7}[rate/4000-2]
	for i := 0; i < n; i++ {
		var input int16
		if i < delay {
			input = s.delay[i]
		} else {
			input = src[(i-delay)*stride]
		}
		var pair [2]int16
		for b := range pair {
			x := int32(input) << 10
			for j, coef := range silkUpsampleCoefficients[b] {
				y := x - s.iir[b][j]
				delta := int32(int64(y) * int64(coef) >> 16)
				x, s.iir[b][j] = s.iir[b][j]+delta, x+delta
			}
			pair[b] = int16(max(-32768, min(32767, (x+512)>>10)))
		}

		var buf [10]int16
		copy(buf[:8], s.fir[:])
		copy(buf[8:], pair[:])
		for j := 0; j < ratio; j++ {
			offset := 2 * j / ratio
			phase := (2 * j % ratio) * 12 / ratio
			a, b := silkResampleCoefficients[phase], silkResampleCoefficients[11-phase]
			var sum int32
			for k := 0; k < 4; k++ {
				sum += int32(buf[offset+k])*a[k] + int32(buf[offset+7-k])*b[k]
			}
			dst[(ratio*i+j)*stride] = int16(max(-32768, min(32767, (sum+16384)>>15)))
		}
		copy(s.fir[:], buf[2:])
	}
	for i := 0; i < delay; i++ {
		s.delay[i] = src[(n-delay+i)*stride]
	}
}

// Preserve the linear resampling history when the native channel count
// changes. SILK's mid/side prediction history is managed separately.
func (d *Decoder) prepareSILKResampler(rate, channels int) {
	if d.silk.rate != rate {
		d.resampler = [2]silkResampler48{}
		return
	}
	if d.silk.count == 1 && channels == 2 {
		d.resampler[1] = d.resampler[0]
	} else if d.silk.count == 2 && channels == 1 {
		a, b := &d.resampler[0], &d.resampler[1]
		for i := range a.delay {
			a.delay[i] = int16((int32(a.delay[i]) + int32(b.delay[i])) >> 1)
		}
		for i := range a.fir {
			a.fir[i] = int16((int32(a.fir[i]) + int32(b.fir[i])) >> 1)
		}
		for i := range a.iir {
			for j := range a.iir[i] {
				a.iir[i][j] = int32((int64(a.iir[i][j]) + int64(b.iir[i][j])) >> 1)
			}
		}
	}
}
