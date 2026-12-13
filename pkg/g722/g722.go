// Package g722 implements ITU-T G.722 at 64 kbit/s (16 kHz, mono).
//
// Based on the original Steve Underwood G.722 codec (2005), as imported into
// Asterisk in 2006. See LICENSE and README.md.
package g722

const (
	SampleRate = 16000
	ClockRate  = 8000 // RFC 3551: RTP clock differs from the PCM sample rate.
	BitRate    = 64000
)

var qmf = [...]int32{3, -11, 12, 32, -210, 951, 3876, -805, 362, -156, 53, -11}
var qm2 = [...]int32{-7408, -1616, 7408, 1616}
var qm4 = [...]int32{0, -20456, -12896, -8968, -6288, -4240, -2584, -1200,
	20456, 12896, 8968, 6288, 4240, 2584, 1200, 0}
var ilb = [...]int32{2048, 2093, 2139, 2186, 2233, 2282, 2332, 2383,
	2435, 2489, 2543, 2599, 2656, 2714, 2774, 2834,
	2896, 2960, 3025, 3091, 3158, 3228, 3298, 3371,
	3444, 3520, 3597, 3676, 3756, 3838, 3922, 4008}
var wl = [...]int32{-60, -30, 58, 172, 334, 538, 1198, 3042}
var rl42 = [...]uint8{0, 7, 6, 5, 4, 3, 2, 1, 7, 6, 5, 4, 3, 2, 1, 0}
var wh = [...]int32{0, -214, 798}
var rh2 = [...]uint8{2, 1, 2, 1}

// A predictor holds the reconstructed signal and difference histories for one
// subband. The coefficients are indexed as in the original block 4 algorithm.
type predictor struct {
	estimate, zero         int32
	pole                   [3]int32
	reconstructed, partial [3]int32
	diff, coeff            [7]int32
	logScale, step         int32
}

type state struct {
	low, high predictor
	delay     [24]int32
}

func (s *state) init() {
	if s.low.step == 0 {
		s.low.step, s.high.step = 32, 8
	}
}

func saturate(v int32) int32 {
	return min(max(v, -32768), 32767)
}

// The quantizers use ones-complement magnitude for negative errors.
func magnitude(v int32) int32 {
	if v < 0 {
		return -v - 1
	}
	return v
}

func (p *predictor) adaptScale(increment, ceiling, bias int32) {
	p.logScale = min(max((p.logScale*127>>7)+increment, 0), ceiling)
	exponent := p.logScale >> 11
	mantissa := ilb[(p.logScale>>6)&31]
	// Scale = 4 * mantissa * 2^(exponent-bias).
	if exponent >= bias {
		p.step = (mantissa << (exponent - bias)) << 2
	} else {
		p.step = (mantissa >> (bias - exponent)) << 2
	}
}

func (p *predictor) lowCode(code byte) {
	difference := (p.step * qm4[code]) >> 15
	p.adaptScale(wl[rl42[code]], 18432, 8)
	p.predict(difference)
}

func (p *predictor) highCode(code byte) {
	difference := (p.step * qm2[code]) >> 15
	p.adaptScale(wh[rh2[code]], 22528, 10)
	p.predict(difference)
}

func sameSign(a, b int32) bool { return (a < 0) == (b < 0) }

// predict implements RECONS, PARREC, UPPOL2, UPPOL1, UPZERO,
// DELAYA, FILTEP, FILTEZ and PREDIC (block 4).
func (p *predictor) predict(d int32) {
	p.diff[0] = d
	p.reconstructed[0] = saturate(p.estimate + d)
	p.partial[0] = saturate(p.zero + d)

	a := saturate(4 * p.pole[1])
	if sameSign(p.partial[0], p.partial[1]) {
		a = -a
	}
	a = min(a, 32767) >> 7
	if sameSign(p.partial[0], p.partial[2]) {
		a += 128
	} else {
		a -= 128
	}
	p.pole[2] = min(max(a+(p.pole[2]*32512>>15), -12288), 12288)

	a = p.pole[1] * 32640 >> 15
	if sameSign(p.partial[0], p.partial[1]) {
		a += 192
	} else {
		a -= 192
	}
	bound := 15360 - p.pole[2]
	p.pole[1] = min(max(a, -bound), bound)

	for i := 6; i > 0; i-- {
		b := p.coeff[i] * 32640 >> 15
		if d != 0 {
			if sameSign(d, p.diff[i]) {
				b += 128
			} else {
				b -= 128
			}
		}
		p.coeff[i] = saturate(b)
		p.diff[i] = p.diff[i-1]
	}
	for i := 2; i > 0; i-- {
		p.reconstructed[i] = p.reconstructed[i-1]
		p.partial[i] = p.partial[i-1]
	}

	pole := saturate((p.pole[1] * saturate(2*p.reconstructed[1]) >> 15) +
		(p.pole[2] * saturate(2*p.reconstructed[2]) >> 15))
	var zero int32
	for i := 1; i <= 6; i++ {
		zero += p.coeff[i] * saturate(2*p.diff[i]) >> 15
	}
	p.zero = saturate(zero)
	p.estimate = saturate(pole + p.zero)
}

// qmfPair computes the two polyphase dot products of the 24-tap QMF.
func (s *state) qmfPair(first, second int32) (even, odd int32) {
	copy(s.delay[:22], s.delay[2:])
	s.delay[22], s.delay[23] = first, second
	for i := 0; i < 12; i++ {
		odd += qmf[i] * s.delay[2*i]
		even += qmf[i] * s.delay[23-2*i]
	}
	return
}
