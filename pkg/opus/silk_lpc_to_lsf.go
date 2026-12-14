package opus

import "math"

// silkLPCToLSF converts a wideband prediction filter to normalized Q15
// frequencies. The encoder need not use the decoder's fixed-point arithmetic.
func silkLPCToLSF(lpc [16]float64) (lsf [16]int32) {
	for attempt := 0; attempt < 5; attempt++ {
		if roots, ok := silkLPCFrequencies(lpc); ok {
			for i, root := range roots {
				lsf[i] = int32(math.Round(root))
			}
			stabilizeSILKLSF(lsf[:], silkLSFDeltaWB[:])
			return
		}

		// Closely spaced roots can fall within one search interval.
		// Bandwidth expansion moves the poles away from the unit circle.
		factor := 0.98
		for i := range lpc {
			lpc[i] *= factor
			factor *= 0.98
		}
	}

	// A flat, stable filter is preferable to a failed spectral analysis.
	for i := range lsf {
		lsf[i] = int32(((i+1)*32768 + 8) / 17)
	}
	return
}

// silkLPCFrequencies finds the alternating roots of P and Q (RFC 6716,
// section 4.2.7.5.6). Divide out their fixed roots at pi and zero first.
func silkLPCFrequencies(lpc [16]float64) (roots [16]float64, ok bool) {
	var p, q [9]float64
	p[0], q[0] = 1, 1
	for i := 1; i <= 8; i++ {
		p[i] = -lpc[i-1] - lpc[16-i] - p[i-1]
		q[i] = -lpc[i-1] + lpc[16-i] + q[i-1]
	}

	even, ok := silkLSFRoots(&p)
	if !ok {
		return roots, false
	}
	odd, ok := silkLSFRoots(&q)
	if !ok {
		return roots, false
	}
	for i := range even {
		if even[i] <= 0 || even[i] >= odd[i] || odd[i] >= 32768 ||
			(i > 0 && even[i] <= odd[i-1]) {
			return roots, false
		}
		roots[2*i], roots[2*i+1] = even[i], odd[i]
	}
	return roots, true
}

// silkLSFRoots searches one symmetric polynomial on the unit circle.
// A grid locates sign changes; bisection refines them below Q15 precision.
func silkLSFRoots(poly *[9]float64) (roots [8]float64, ok bool) {
	const step = 128
	count := 0
	previous := silkLSFPoly(poly, 0)
	for x := step; x <= 32768; x += step {
		value := silkLSFPoly(poly, float64(x))
		if (previous > 0) != (value > 0) {
			if count == len(roots) {
				return roots, false
			}
			lo, hi := float64(x-step), float64(x)
			for j := 0; j < 12; j++ {
				mid := (lo + hi) / 2
				if (silkLSFPoly(poly, mid) > 0) == (previous > 0) {
					lo = mid
				} else {
					hi = mid
				}
			}
			roots[count] = (lo + hi) / 2
			count++
		}
		previous = value
	}
	return roots, count == len(roots)
}

// silkLSFPoly evaluates the symmetric degree-16 polynomial after removing
// its phase factor: c[8] + 2*sum(c[8-k]*cos(k*w)), using the cosine recurrence.
func silkLSFPoly(c *[9]float64, frequency float64) float64 {
	x := 2 * math.Cos(frequency*(math.Pi/32768))
	var b1, b2 float64
	for i := 0; i < 8; i++ {
		b1, b2 = x*b1-b2+c[i], b1
	}
	return x*b1 - 2*b2 + c[8]
}
