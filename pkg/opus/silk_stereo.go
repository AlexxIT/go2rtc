package opus

import "math"

// RFC 6716, section 4.2.7.1, Tables 6 and 7.
func decodeSILKStereoWeights(d *rangeDecoder) [2]int32 {
	n := d.decodeICDF([]uint8{249, 247, 246, 245, 244, 234, 210, 202, 201, 200, 197, 174, 82, 59, 56, 55, 54, 46, 22, 12, 11, 10, 9, 7, 0}, 8)
	table := [...]int32{-13732, -10050, -8266, -7526, -6500, -5000, -2950, -820, 820, 2950, 5000, 6500, 7526, 8266, 10050, 13732}
	var weights [2]int32
	for ch, group := range [2]int{n / 5, n % 5} {
		i := group*3 + d.decodeICDF([]uint8{171, 85, 0}, 8)
		j := int32(d.decodeICDF([]uint8{205, 154, 102, 51, 0}, 8))
		weights[ch] = table[i] + ((table[i+1]-table[i])*6554>>16)*(2*j+1)
	}
	weights[0] -= weights[1]
	return weights
}

func decodeSILKMidOnly(d *rangeDecoder) bool {
	return d.decodeICDF([]uint8{64, 0}, 8) != 0
}

// silkStereo retains the predictor weights and samples across frames.
// Even mono output has the one-sample delay required by section 4.2.8.
type silkStereo struct {
	weights [2]int32
	mid     [2]int16
	side    int16
}

func (s *silkStereo) unmix(dst, mid, side []int16, weights [2]int32, rate, channels int) {
	n := rate * 8 / 1000
	for i, m := range mid {
		if channels == 1 {
			dst[i] = s.mid[1]
		} else {
			f := float64(min(i, n)) / float64(n)
			w0 := (float64(s.weights[0]) + f*float64(weights[0]-s.weights[0])) / 8192
			w1 := (float64(s.weights[1]) + f*float64(weights[1]-s.weights[1])) / 8192
			p0 := (float64(s.mid[0]) + 2*float64(s.mid[1]) + float64(m)) / 4
			p := float64(s.side) + w0*p0 + w1*float64(s.mid[1])
			dst[2*i] = int16(min(32767, max(-32768, math.Round(float64(s.mid[1])+p))))
			dst[2*i+1] = int16(min(32767, max(-32768, math.Round(float64(s.mid[1])-p))))
		}
		s.mid = [2]int16{s.mid[1], m}
		s.side = side[i]
	}
	s.weights = weights
}
