package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

// decodeStereoTheta uses a stepped PDF for coupled bands, biased towards
// the mid channel. Intensity stereo transmits only an optional inversion.
func (p *celtBandCoder) decodeStereoTheta(n, budget, lm int, intensity bool) (s celtTheta, invert bool) {
	qn := celtThetaResolution(n, budget, celtLogN[p.band]+lm*celtBit, true)
	before := p.d.tellFrac()
	if intensity || qn == 1 {
		if budget > 2*celtBit && p.remaining > 2*celtBit {
			invert = p.d.decodeBit(2)
		}
	} else {
		var index int
		if n == 2 {
			index = int(p.d.decodeUint(uint32(qn + 1)))
		} else {
			half := qn / 2
			boundary := 3 * (half + 1)
			total := boundary + half
			v := int(p.d.decode(uint32(total)))
			low, freq := v, 1
			if v < boundary {
				index = v / 3
				low, freq = index*3, 3
			} else {
				index = half + 1 + v - boundary
			}
			p.d.update(uint32(low), uint32(low+freq), uint32(total))
		}
		s.angle = index * 16384 / qn
	}
	s.cost = p.d.tellFrac() - before
	s.setGains(n)
	return
}

// codeStereoBand codes coupled stereo. The folding output is the
// normalized mid vector, before conversion to left and right channels.
// Independent (dual stereo) bands use two calls to decodeBand instead.
func (p *celtBandCoder) codeStereoBand(x, y, lowband, folded []float32, budget, lm, blocks, tf int, fill uint32, intensity bool) uint32 {
	n := len(x)
	if n == 1 {
		p.codeBand(x, nil, folded, budget, lm, blocks, tf, 1, fill)
		p.codeBand(y, nil, nil, budget, lm, blocks, tf, 1, fill)
		return 1
	}

	var s celtTheta
	var invert bool
	if p.e != nil {
		s, invert = p.encodeStereoTheta(x, y, budget, lm, intensity)
	} else {
		s, invert = p.decodeStereoTheta(n, budget, lm, intensity)
	}
	budget -= s.cost
	p.remaining -= s.cost
	mid, side := float32(s.mid)/32768, float32(s.side)/32768

	var mask uint32
	if n == 2 {
		// The two-dimensional side vector is orthogonal to the mid.
		// Only one raw sign bit is required when both are nonzero.
		sign := float32(1)
		if s.angle != 0 && s.angle != 16384 {
			budget -= celtBit
			p.remaining -= celtBit
		}
		primary, other := x, y
		if s.angle > 8192 {
			primary, other = y, x
		}
		if s.angle != 0 && s.angle != 16384 {
			var negative bool
			if p.e != nil {
				negative = primary[0]*other[1]-primary[1]*other[0] < 0
				var bit uint32
				if negative {
					bit = 1
				}
				p.e.rawBits(bit, 1)
			} else {
				negative = p.d.rawBits(1) != 0
			}
			if negative {
				sign = -1
			}
		}
		mask = p.codeBand(primary, lowband, folded, budget, lm, blocks, tf, 1, fill)
		other[0], other[1] = -sign*primary[1], sign*primary[0]
		for i := range x {
			m, v := mid*x[i], side*y[i]
			x[i], y[i] = m-v, m+v
		}
	} else {
		if s.angle == 16384 {
			fill = 0
		}
		midBits := max(0, min(budget, (budget-s.delta)/2))
		sideBits := budget - midBits
		before := p.remaining
		if midBits >= sideBits {
			mask = p.codeBand(x, lowband, folded, midBits, lm, blocks, tf, 1, fill)
			if spare := midBits - (before - p.remaining); spare > 24 && s.angle != 0 {
				sideBits += spare - 24
			}
			mask |= p.codeBand(y, nil, nil, sideBits, lm, blocks, tf, side, 0)
		} else {
			mask = p.codeBand(y, nil, nil, sideBits, lm, blocks, tf, side, 0)
			if spare := sideBits - (before - p.remaining); spare > 24 && s.angle != 16384 {
				midBits += spare - 24
			}
			mask |= p.codeBand(x, lowband, folded, midBits, lm, blocks, tf, 1, fill)
		}
		celtStereoMerge(x, y, mid)
	}
	if invert {
		for i := range y {
			y[i] = -y[i]
		}
	}
	return mask
}

func celtStereoMerge(x, y []float32, mid float32) {
	// The mid is normalized, while the side already includes its gain.
	var cross, sideEnergy float64
	for i, v := range y {
		cross += float64(x[i]) * float64(v)
		sideEnergy += float64(v) * float64(v)
	}
	energy := float64(mid)*float64(mid) + sideEnergy
	cross *= 2 * float64(mid)
	left, right := energy-cross, energy+cross
	if left < 6e-4 || right < 6e-4 {
		copy(y, x)
		return
	}
	lg, rg := float32(1/math.Sqrt(left)), float32(1/math.Sqrt(right))
	for i := range x {
		m, s := mid*x[i], y[i]
		x[i], y[i] = (m-s)*lg, (m+s)*rg
	}
}
