package opus

import "math"

// encodeStereoTheta selects the angle from the normalized left and right
// vectors, then converts them to mid and side for the shared band coder.
func (p *celtBandCoder) encodeStereoTheta(x, y []float32, budget, lm int, intensity bool) (s celtTheta, invert bool) {
	n := len(x)
	qn := celtThetaResolution(n, budget, celtLogN[p.band]+lm*celtBit, true)
	before := p.e.tellFrac()
	var em, es float64
	for i, v := range x {
		m, side := float64(v)+float64(y[i]), float64(y[i])-float64(v)
		em += m * m
		es += side * side
	}

	if intensity || qn == 1 {
		if budget > 2*celtBit && p.remaining > 2*celtBit {
			invert = es > em
			p.e.encodeBit(invert, 2)
		}
	} else {
		angle := math.Atan2(math.Sqrt(es), math.Sqrt(em))
		index := int(math.Floor(angle*float64(qn)*2/math.Pi + .5))
		if n == 2 {
			p.e.encodeUint(uint32(index), uint32(qn+1))
		} else {
			half := qn / 2
			boundary := 3 * (half + 1)
			low, freq := index*3, 3
			if index > half {
				low, freq = boundary+index-half-1, 1
			}
			p.e.encode(uint32(low), uint32(low+freq), uint32(boundary+half))
		}
		s.angle = index * 16384 / qn
	}
	s.cost = p.e.tellFrac() - before
	s.setGains(n)

	// Intensity stereo shares a shape. Both input vectors are normalized;
	// use equal weights and align their phase when inversion is signalled.
	for i, v := range x {
		r := y[i]
		if invert {
			r = -r
		}
		x[i], y[i] = (v+r)*.5, (r-v)*.5
	}
	return
}
