package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

func (p *celtBandCoder) fold(dst, lowband []float32, blocks int, gain float32, fill uint32) uint32 {
	fill &= (1 << blocks) - 1
	if fill == 0 {
		clear(dst)
		return 0
	}

	for i := range dst {
		p.seed = 1664525*p.seed + 1013904223
		if lowband == nil {
			dst[i] = float32(int32(p.seed) >> 20)
		} else if p.seed&0x8000 != 0 {
			dst[i] = lowband[i] + 1.0/256
		} else {
			dst[i] = lowband[i] - 1.0/256
		}
	}
	if lowband == nil {
		fill = (1 << blocks) - 1
	}
	celtNormalizeBand(dst, gain)
	return fill
}

func celtNormalizeBand(x []float32, gain float32) {
	var energy float64
	for _, v := range x {
		energy += float64(v) * float64(v)
	}
	if energy == 0 {
		return
	}
	scale := gain / float32(math.Sqrt(energy))
	for i := range x {
		x[i] *= scale
	}
}

// celtSpreadVector undoes the encoder's orthogonal spreading rotation.
// Each time block is rotated independently; the collapse mask is computed
// from the original pulses, not the rotated coefficients.
func celtSpreadVector(x []float32, blocks, k, spread int) {
	celtRotateSpectrum(x, blocks, k, spread, false)
}

func celtRotateSpectrum(x []float32, blocks, k, spread int, forward bool) {
	n := len(x)
	if spread == celtSpreadNone || 2*k >= n {
		return
	}
	factor := [...]int{15, 10, 5}[spread-1]
	gain := float64(n) / float64(n+factor*k)
	angle := math.Pi / 4 * gain * gain
	sin, cos := math.Sincos(angle)
	width := n / blocks
	stride := 0
	if width >= 8 {
		stride = 1
		for (stride*stride+stride)*blocks+(blocks>>2) < n {
			stride++
		}
	}
	for start := 0; start < n; start += width {
		v := x[start : start+width]
		if forward {
			celtRotate(v, 1, float32(cos), -float32(sin))
			if stride != 0 {
				celtRotate(v, stride, float32(sin), -float32(cos))
			}
		} else {
			if stride != 0 {
				celtRotate(v, stride, float32(sin), float32(cos))
			}
			celtRotate(v, 1, float32(cos), float32(sin))
		}
	}
}

func celtRotate(x []float32, stride int, c, s float32) {
	for i := 0; i < len(x)-stride; i++ {
		a, b := x[i], x[i+stride]
		x[i], x[i+stride] = c*a-s*b, s*a+c*b
	}
	for i := len(x) - 2*stride - 1; i >= 0; i-- {
		a, b := x[i], x[i+stride]
		x[i], x[i+stride] = c*a-s*b, s*a+c*b
	}
}

func celtHaar(x []float32, n, stride int) {
	const scale = 0.7071067811865476
	for j := 0; j < n/2; j++ {
		for i := 0; i < stride; i++ {
			a := (2*j)*stride + i
			b := a + stride
			x[a], x[b] = (x[a]+x[b])*scale, (x[a]-x[b])*scale
		}
	}
}

var celtHadamardOrder = [...]int{
	1, 0,
	3, 0, 2, 1,
	7, 0, 4, 3, 6, 1, 5, 2,
	15, 0, 8, 7, 12, 3, 11, 4, 14, 1, 9, 6, 13, 2, 10, 5,
}

// celtInterleave converts between frequency and time-block order. Long
// blocks use a sequency permutation when their time resolution is increased.
func celtInterleave(x []float32, width, blocks int, long, inverse bool) {
	var tmp [celtMaxBandSize]float32
	for i := 0; i < blocks; i++ {
		order := i
		if long && blocks > 1 {
			order = celtHadamardOrder[blocks-2+i]
		}
		for j := 0; j < width; j++ {
			from, to := j*blocks+i, order*width+j
			if inverse {
				from, to = to, from
			}
			tmp[to] = x[from]
		}
	}
	copy(x, tmp[:len(x)])
}

// codeBand handles the time-frequency changes around a mono partition.
// lowband is in frequency order and is never modified. The optional folded
// output is scaled by sqrt(N) for reuse by a later band.
func (p *celtBandCoder) codeBand(dst, lowband, folded []float32, budget, lm, blocks, tf int, gain float32, fill uint32) uint32 {
	n := len(dst)
	if n == 1 {
		negative := false
		if p.remaining >= celtBit {
			if p.e != nil {
				negative = dst[0] < 0
				var sign uint32
				if negative {
					sign = 1
				}
				p.e.rawBits(sign, 1)
			} else {
				negative = p.d.rawBits(1) != 0
			}
			p.remaining -= celtBit
		}
		dst[0] = 1
		if negative {
			dst[0] = -1
		}
		if folded != nil {
			folded[0] = dst[0]
		}
		return 1
	}

	long := blocks == 1
	width := n / blocks
	recombine := max(0, tf)
	var scratch [celtMaxBandSize]float32
	if lowband != nil {
		copy(scratch[:n], lowband)
		lowband = scratch[:n]
	}
	for k := 0; k < recombine; k++ {
		if p.e != nil {
			celtHaar(dst, n>>k, 1<<k)
		}
		if lowband != nil {
			celtHaar(lowband, n>>k, 1<<k)
		}
		var merged uint32
		for i := 0; i < blocks>>k; i += 2 {
			if fill&(3<<i) != 0 {
				merged |= 1 << (i / 2)
			}
		}
		fill = merged
	}
	blocks >>= recombine
	width <<= recombine

	divide := 0
	for width&1 == 0 && tf < 0 {
		if p.e != nil {
			celtHaar(dst, width, blocks)
		}
		if lowband != nil {
			celtHaar(lowband, width, blocks)
		}
		fill |= fill << blocks
		blocks <<= 1
		width >>= 1
		divide++
		tf++
	}
	if blocks > 1 {
		if p.e != nil {
			celtInterleave(dst, width>>recombine, blocks<<recombine, long, false)
		}
		if lowband != nil {
			celtInterleave(lowband, width>>recombine, blocks<<recombine, long, false)
		}
	}
	mask := p.codePartition(dst, budget, lm, blocks, gain, lowband, fill)
	if blocks > 1 {
		celtInterleave(dst, width>>recombine, blocks<<recombine, long, true)
	}

	for k := 0; k < divide; k++ {
		blocks >>= 1
		width <<= 1
		mask |= mask >> blocks
		celtHaar(dst, width, blocks)
	}
	for k := 0; k < recombine; k++ {
		var expanded uint32
		for i := 0; i < 8; i++ {
			if mask&(1<<i) != 0 {
				expanded |= 3 << (2 * i)
			}
		}
		mask = expanded
		celtHaar(dst, n>>k, 1<<k)
	}
	blocks <<= recombine
	if folded != nil {
		scale := float32(math.Sqrt(float64(n)))
		for i, v := range dst {
			folded[i] = v * scale
		}
	}
	return mask & ((1 << blocks) - 1)
}
