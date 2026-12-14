package opus

import (
	"math/bits"
	"slices"
)

// reconstructSILKLSF converts the two-stage indices into normalized Q15
// frequencies (RFC 6716, sections 4.2.7.5.2-4.2.7.5.4).
// Only the first 10 entries are used for NB/MB, all 16 for WB.
func reconstructSILKLSF(indices silkLSFIndices, wideband bool) (lsf [16]int32) {
	cb := silkLSFCodebookNB[indices.stage1][:]
	pred := silkLSFPredNB[:]
	selection := silkLSFPredSelectNB[indices.stage1]
	delta := silkLSFDeltaNB[:]
	step := int32(11796)
	if wideband {
		cb = silkLSFCodebookWB[indices.stage1][:]
		pred = silkLSFPredWB[:]
		selection = silkLSFPredSelectWB[indices.stage1]
		delta = silkLSFDeltaWB[:]
		step = 9830
	}

	// Undo backward prediction of the stage-2 residual in Q10.
	order := len(cb)
	var residual int32
	for i := order - 1; i >= 0; i-- {
		if i < order-1 {
			weight := pred[i+int(selection>>i&1)*(order-1)]
			residual = residual * int32(weight) >> 8
		}
		residual += silkLSFResidual(int32(indices.stage2[i]), step)

		weight := silkLSFCodebookWeight(cb, i)
		lsf[i] = min(32767, max(0, int32(cb[i])<<7+(residual<<14)/weight))
	}

	stabilizeSILKLSF(lsf[:order], delta)
	return
}

// silkLSFResidual dequantizes a stage-2 symbol in Q10.
func silkLSFResidual(index, step int32) int32 {
	q := index << 10
	if q > 0 {
		q -= 102
	} else if q < 0 {
		q += 102
	}
	return q * step >> 16
}

// silkLSFCodebookWeight uses neighboring Q8 frequencies, with 0 and 256
// as virtual endpoints.
func silkLSFCodebookWeight(cb []uint8, i int) int32 {
	left, right := int32(0), int32(256)
	if i > 0 {
		left = int32(cb[i-1])
	}
	if i+1 < len(cb) {
		right = int32(cb[i+1])
	}
	center := int32(cb[i])
	return silkLSFWeight(center-left, right-center)
}

// silkLSFWeight computes the Q9 square root approximation from section
// 4.2.7.5.3. Both spacings are positive Q8 codebook differences.
func silkLSFWeight(left, right int32) int32 {
	square := uint32(1024/left+1024/right) << 16
	n := bits.Len32(square)
	frac := int32(square >> (n - 8) & 127)
	base := int32(46214)
	if n&1 != 0 {
		base = 32768
	}
	base >>= (32 - n) >> 1
	return base + (213 * frac * base >> 16)
}

// stabilizeSILKLSF enforces the minimum spacing between frequencies and
// their distances from 0 and 32768 (section 4.2.7.5.4).
func stabilizeSILKLSF(lsf, delta []int32) {
	order := len(lsf)
	for loop := 0; loop < 20; loop++ {
		// Find the largest spacing violation, including the endpoints.
		index, distance := 0, lsf[0]-delta[0]
		for i := 1; i < order; i++ {
			if d := lsf[i] - lsf[i-1] - delta[i]; d < distance {
				index, distance = i, d
			}
		}
		if d := 32768 - lsf[order-1] - delta[order]; d < distance {
			index, distance = order, d
		}
		if distance >= 0 {
			return
		}

		switch index {
		case 0:
			lsf[0] = delta[0]
		case order:
			lsf[order-1] = 32768 - delta[order]
		default:
			// Move the two frequencies apart around their center, leaving
			// enough room for all the other minimum spacings.
			half := delta[index] >> 1
			low, high := half, 32768-half
			for _, d := range delta[:index] {
				low += d
			}
			for _, d := range delta[index+1:] {
				high -= d
			}
			center := (lsf[index-1] + lsf[index] + 1) >> 1
			center = max(low, min(high, center))
			lsf[index-1] = center - half
			lsf[index] = lsf[index-1] + delta[index]
		}
	}

	// If local corrections did not converge, sort and enforce the limits
	// in both directions. Saturate the forward pass like the reference.
	slices.Sort(lsf)
	previous := int32(0)
	for i := range lsf {
		lsf[i] = max(lsf[i], min(32767, previous+delta[i]))
		previous = lsf[i]
	}
	next := int32(32768)
	for i := order - 1; i >= 0; i-- {
		lsf[i] = min(lsf[i], next-delta[i+1])
		next = lsf[i]
	}
}
