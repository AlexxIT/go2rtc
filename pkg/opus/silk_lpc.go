package opus

import "math/bits"

// silkFrameLPC returns Q12 prediction coefficients for the two halves of a
// SILK frame. The previous Q15 frequencies must be omitted after a reset
// a bandwidth change, or an uncoded side frame. A 10 ms frame has weight 4 (no interpolation).
// RFC 6716, section 4.2.7.5.5.
func silkFrameLPC(current, previous []int32, weight int) (first, second [16]int16) {
	second = silkLSFToLPC(current)
	if len(previous) != len(current) || weight == 4 {
		return second, second
	}

	var lsf [16]int32
	for i, v := range current {
		lsf[i] = previous[i] + (int32(weight) * (v - previous[i]) >> 2)
	}
	first = silkLSFToLPC(lsf[:len(current)])
	return
}

// silkLSFToLPC converts 10 or 16 normalized Q15 frequencies to a stable
// Q12 prediction filter (RFC 6716, sections 4.2.7.5.6-4.2.7.5.8).
func silkLSFToLPC(lsf []int32) (lpc [16]int16) {
	order := len(lsf)
	ordering := []int{0, 9, 6, 3, 4, 5, 8, 1, 2, 7}
	if order == 16 {
		ordering = []int{0, 15, 8, 7, 4, 11, 12, 3, 2, 13, 10, 5, 6, 9, 14, 1}
	}

	// Interpolate the cosine table and reorder for numerical accuracy.
	var cos [16]int64
	for i, v := range lsf {
		index, frac := v>>8, v&255
		lo, hi := silkLSFCos[index], silkLSFCos[index+1]
		cos[ordering[i]] = int64((lo*256 + (hi-lo)*frac + 4) >> 3)
	}

	p := silkLPCPoly(cos[:order], 0)
	q := silkLPCPoly(cos[:order], 1)
	var a [16]int64 // Q17 before rounding to Q12
	for i := 0; i < order/2; i++ {
		sum := p[i+1] + p[i]
		diff := q[i+1] - q[i]
		a[i], a[order-1-i] = -diff-sum, diff-sum
	}

	// Limit the coefficient magnitudes before converting to int16.
	for round := 0; round < 10; round++ {
		var largest int64
		var index int
		for i, v := range a[:order] {
			if v = max(v, -v); v > largest {
				largest, index = v, i
			}
		}
		peak := min((largest+16)>>5, 163838)
		if peak <= 32767 {
			break
		}
		chirp := 65470 - ((peak-32767)<<14)/(peak*int64(index+1)>>2)
		silkLPCExpand(a[:order], chirp)
		if round == 9 {
			for i, v := range a[:order] {
				a[i] = min(32767, max(-32768, (v+16)>>5)) << 5
			}
		}
	}

	// Quantization can make the filter unstable. Reduce its prediction
	// gain until it passes the stability checks, ending with a zero filter
	// if necessary (the last chirp is zero).
	for round := 0; ; round++ {
		for i, v := range a[:order] {
			lpc[i] = int16((v + 16) >> 5)
		}
		if silkLPCStable(lpc[:order]) || round == 16 {
			return
		}
		silkLPCExpand(a[:order], 65536-(2<<round))
	}
}

// silkLPCPoly evaluates one symmetric polynomial in Q16. Only the first
// half of its coefficients is needed; parity selects the even or odd roots.
func silkLPCPoly(cos []int64, parity int) (p [9]int64) {
	p[0], p[1] = 65536, -cos[parity]
	for k := 1; k < len(cos)/2; k++ {
		c := cos[2*k+parity]
		p[k+1] = 2*p[k-1] - ((c*p[k] + 32768) >> 16)
		for j := k; j > 1; j-- {
			p[j] += p[j-2] - ((c*p[j-1] + 32768) >> 16)
		}
		p[1] -= c
	}
	return
}

// silkLPCExpand applies successive powers of a Q16 bandwidth expansion factor.
func silkLPCExpand(a []int64, chirp int64) {
	factor := chirp
	for i := range a {
		a[i] = a[i] * factor >> 16
		factor = (factor*chirp + 32768) >> 16
	}
}

// silkLPCStable checks the Q12 filter using the fixed-point Levinson
// recurrence. RFC 8251 section 6 requires saturation of the numerator
// and rejection of overflowing coefficients before the next iteration.
func silkLPCStable(lpc []int16) bool {
	return silkLPCInverseGain(lpc) != 0
}

// silkLPCInverseGain returns the inverse LPC prediction gain in Q30,
// or zero for an unstable filter. PLC uses the same stability recurrence.
func silkLPCInverseGain(lpc []int16) int64 {
	var a, next [16]int64 // Q24
	var dc int32
	for i, v := range lpc {
		dc += int32(v)
		a[i] = int64(v) << 12
	}
	if dc >= 4096 {
		return 0
	}

	gain := int64(1 << 30)
	for k := len(lpc) - 1; k >= 0; k-- {
		if a[k] < -16773022 || a[k] > 16773022 {
			return 0
		}
		rc := -a[k] << 7 // Q31 reflection coefficient
		div := (1 << 30) - (rc * rc >> 32)
		gain = (gain * div >> 32) << 2
		if gain < 107374 {
			return 0
		}
		if k == 0 {
			return gain
		}

		// Approximate the reciprocal as specified, preserving the rounding
		// of the reference decoder instead of using exact division.
		n := bits.Len64(uint64(div))
		normalized := div << (31 - n)
		inv := ((1 << 29) - 1) / (normalized >> 16)
		err := (1 << 29) - (normalized * inv >> 16)
		inv = (inv << 16) + (err * inv >> 13)

		for i := 0; i < k; i++ {
			num := a[i] - ((a[k-1-i]*rc + (1 << 30)) >> 31)
			num = min(1<<31-1, max(-1<<31, num))
			v := (num*inv + (1 << (n - 1))) >> n
			if v < -1<<31 || v > 1<<31-1 {
				return 0
			}
			next[i] = v
		}
		a, next = next, a
	}
	return gain
}

// RFC 6716, Table 28: cosine approximation in Q12, including both endpoints.
var silkLSFCos = [...]int32{
	4096, 4095, 4091, 4085, 4076, 4065, 4052, 4036,
	4017, 3997, 3973, 3948, 3920, 3889, 3857, 3822,
	3784, 3745, 3703, 3659, 3613, 3564, 3513, 3461,
	3406, 3349, 3290, 3229, 3166, 3102, 3035, 2967,
	2896, 2824, 2751, 2676, 2599, 2520, 2440, 2359,
	2276, 2191, 2106, 2019, 1931, 1842, 1751, 1660,
	1568, 1474, 1380, 1285, 1189, 1093, 995, 897,
	799, 700, 601, 501, 401, 301, 201, 101,
	0, -101, -201, -301, -401, -501, -601, -700,
	-799, -897, -995, -1093, -1189, -1285, -1380, -1474,
	-1568, -1660, -1751, -1842, -1931, -2019, -2106, -2191,
	-2276, -2359, -2440, -2520, -2599, -2676, -2751, -2824,
	-2896, -2967, -3035, -3102, -3166, -3229, -3290, -3349,
	-3406, -3461, -3513, -3564, -3613, -3659, -3703, -3745,
	-3784, -3822, -3857, -3889, -3920, -3948, -3973, -3997,
	-4017, -4036, -4052, -4065, -4076, -4085, -4091, -4095,
	-4096,
}
