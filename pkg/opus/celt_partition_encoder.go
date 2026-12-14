package opus

import "math"

// encodeCELTTheta chooses the nearest angle from the relative energy of
// the two halves. The decoder's integer gains determine the reconstruction
// and bit allocation, not the floating-point analysis angle.
func encodeCELTTheta(e *rangeEncoder, mid, side []float32, budget, pulseCap, blocks int) (s celtTheta) {
	n := len(mid)
	qn := celtThetaResolution(n, budget, pulseCap, false)
	before := e.tellFrac()
	if qn > 1 {
		var em, es float64
		for i, v := range mid {
			em += float64(v) * float64(v)
			es += float64(side[i]) * float64(side[i])
		}
		angle := math.Atan2(math.Sqrt(es), math.Sqrt(em))
		index := int(math.Floor(angle*float64(qn)*2/math.Pi + 0.5))
		if blocks > 1 {
			e.encodeUint(uint32(index), uint32(qn+1))
		} else {
			half := qn / 2
			total := (half + 1) * (half + 1)
			freq := min(index+1, qn+1-index)
			low := index * (index + 1) / 2
			if index > half {
				low = total - freq*(freq+1)/2
			}
			e.encode(uint32(low), uint32(low+freq), uint32(total))
		}
		s.angle = index * 16384 / qn
	}
	s.cost = e.tellFrac() - before
	s.setGains(n)
	return
}
