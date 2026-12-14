package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

const (
	celtMaxBandSize = 176 // (100 - 78) << 3
	celtMaxPulses   = 128 // largest pulse count in the standard CELT mode
)

// celtPVQRow computes U(n, 0...k+1) and V(n,k), the number of signed
// pulse vectors with n dimensions and an L1 norm of k.
// A single row suffices: U(n,k) = U(n-1,k) + U(n,k-1) + U(n-1,k-1).
func celtPVQRow(n, k int, u *[celtMaxPulses + 2]uint32) uint32 {
	if n < 1 || n > celtMaxBandSize || k < 0 || k > celtMaxPulses {
		return 0
	}

	u[0] = 0
	for j := 1; j <= k+1; j++ {
		u[j] = 1 // U(1,j)
	}

	for i := 1; i < n; i++ {
		var diagonal uint32
		for j := 1; j <= k+1; j++ {
			old := u[j]
			v := uint64(old) + uint64(u[j-1]) + uint64(diagonal)
			if v > math.MaxUint32 {
				return 0
			}
			u[j] = uint32(v)
			diagonal = old
		}
	}

	v := uint64(u[k]) + uint64(u[k+1])
	if v > math.MaxUint32 {
		return 0
	}
	return uint32(v)
}

// decodeCELTPulses decodes one unsplit PVQ vector. A zero pulse count
// consumes no bits. The caller handles band folding and spreading.
func decodeCELTPulses(d *rangeDecoder, dst []int, k int) bool {
	var u [celtMaxPulses + 2]uint32
	total := celtPVQRow(len(dst), k, &u)
	if total == 0 {
		return false
	}

	index := d.decodeUint(total)
	for i := range dst {
		if k == 0 {
			clear(dst[i:])
			break
		}

		// Negative first coefficients follow all non-negative ones.
		negative := index >= u[k+1]
		if negative {
			index -= u[k+1]
		}

		remaining := k
		for u[remaining] > index {
			remaining--
		}
		index -= u[remaining]
		dst[i] = k - remaining
		if negative {
			dst[i] = -dst[i]
		}
		k = remaining

		// Reverse the recurrence to get U(n-1,j) for the next coefficient.
		// Only the entries for the remaining pulses are needed.
		if k > 0 {
			celtPVQPreviousRow(&u, k)
		}
	}
	return !d.failed
}

// celtPVQPreviousRow reverses the U recurrence in place.
func celtPVQPreviousRow(u *[celtMaxPulses + 2]uint32, k int) {
	var diagonal uint32
	for j := 1; j <= k+1; j++ {
		old := u[j]
		u[j] = old - diagonal - u[j-1]
		diagonal = old
	}
}

// normalizeCELTPulses converts the integer pulse vector to unit energy.
// A zero vector is left at zero until the caller applies band folding.
func normalizeCELTPulses(dst []float32, pulses []int) {
	var energy int
	for _, v := range pulses {
		energy += v * v
	}
	if energy == 0 {
		clear(dst)
		return
	}

	scale := float32(1 / math.Sqrt(float64(energy)))
	for i, v := range pulses {
		dst[i] = float32(v) * scale
	}
}
