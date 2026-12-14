package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

const celtMaxFineBits = 8

// Allocation vectors in units of 1/32 bit per MDCT coefficient.
var celtAllocationVectors = [...][celtBandCount]uint8{
	{},
	{90, 80, 75, 69, 63, 56, 49, 40, 34, 29, 20, 18, 10, 0, 0, 0, 0, 0, 0, 0, 0},
	{110, 100, 90, 84, 78, 71, 65, 58, 51, 45, 39, 32, 26, 20, 12, 0, 0, 0, 0, 0, 0},
	{118, 110, 103, 93, 86, 80, 75, 70, 65, 59, 53, 47, 40, 31, 23, 15, 4, 0, 0, 0, 0},
	{126, 119, 112, 104, 95, 89, 83, 78, 72, 66, 60, 54, 47, 39, 32, 25, 17, 12, 1, 0, 0},
	{134, 127, 120, 114, 103, 97, 91, 85, 78, 72, 66, 60, 54, 47, 41, 35, 29, 23, 16, 10, 1},
	{144, 137, 130, 124, 113, 107, 101, 95, 88, 82, 76, 70, 64, 57, 51, 45, 39, 33, 26, 15, 1},
	{152, 145, 138, 132, 123, 117, 111, 105, 98, 92, 86, 80, 74, 67, 61, 55, 49, 43, 36, 20, 1},
	{162, 155, 148, 142, 133, 127, 121, 115, 108, 102, 96, 90, 84, 77, 71, 65, 59, 53, 46, 30, 1},
	{172, 165, 158, 152, 143, 137, 131, 125, 118, 112, 106, 100, 94, 87, 81, 75, 69, 63, 56, 45, 20},
	{200, 200, 200, 200, 200, 200, 200, 200, 198, 193, 188, 183, 178, 173, 168, 163, 158, 153, 148, 129, 104},
}

// Rounded-up log2 values in eighths of a bit, for band widths and
// the number of possible intensity stereo boundaries respectively.
var celtLogN = [celtBandCount]int{0, 0, 0, 0, 0, 0, 0, 0, 8, 8, 8, 8, 16, 16, 16, 21, 21, 24, 29, 34, 36}
var celtLog2Frac = [...]int{0, 8, 13, 16, 19, 21, 23, 24, 26, 27, 28, 29, 30, 31, 32, 32, 33, 34, 34, 35, 36, 36}

type celtBitAllocation struct {
	pulses       [celtBandCount]int // PVQ budget in eighths of a bit, not pulse counts
	fine         [celtBandCount]int // raw bits per channel
	finePriority [celtBandCount]bool
	codedBands   int // exclusive upper bound for PVQ
	intensity    int // first intensity stereo band
	dualStereo   bool
	balance      int // unused budget above the allocation caps
}

// decodeCELTBitAllocation interpolates the fixed allocation vectors, reads
// band skipping and stereo decisions, and splits the budget into energy and PVQ.
func decodeCELTBitAllocation(d *rangeDecoder, f celtFrame, a celtAllocation) celtBitAllocation {
	return celtAllocationCoder{d: d}.bitAllocation(f, a, celtBitAllocation{})
}

// encodeCELTBitAllocation requests a coded-band boundary, intensity boundary
// and dual stereo flag. Forced skips and reserved bits can limit the result.
// The PVQ and fine energy budgets are implicit, not transmitted.
func encodeCELTBitAllocation(e *rangeEncoder, f celtFrame, a celtAllocation, codedBands, intensity int, dualStereo bool) celtBitAllocation {
	return celtAllocationCoder{e: e}.bitAllocation(f, a, celtBitAllocation{codedBands: codedBands, intensity: intensity, dualStereo: dualStereo})
}

func (c celtAllocationCoder) bitAllocation(f celtFrame, a celtAllocation, requested celtBitAllocation) (out celtBitAllocation) {
	total := max(0, a.bits)
	floor := f.channels * celtBit

	// Reserve the termination flag for band skipping, then stereo parameters.
	skipReserve, intensityReserve, dualReserve := 0, 0, 0
	if total >= celtBit {
		skipReserve = celtBit
		total -= skipReserve
	}
	if f.channels == 2 {
		if n := celtLog2Frac[f.end-f.start]; n <= total {
			intensityReserve = n
			total -= n
			if total >= celtBit {
				dualReserve = celtBit
				total -= dualReserve
			}
		}
	}

	var threshold, trim [celtBandCount]int
	skipStart := f.start
	for i := f.start; i < f.end; i++ {
		width := celtBands[i+1] - celtBands[i]
		n := width << f.lm
		threshold[i] = max(floor, 3*n*celtBit>>4)
		trim[i] = f.channels * n * (a.trim - 5 - f.lm) * (f.end - i - 1) * celtBit >> 6
		if n == 1 {
			trim[i] -= floor
		}
		if a.boosts[i] > 0 {
			skipStart = i
		}
	}

	// Find the two adjacent allocation vectors that bracket the budget.
	vector := func(index int) (v [celtBandCount]int) {
		for i := f.start; i < f.end; i++ {
			if index == len(celtAllocationVectors) {
				v[i] = a.caps[i]
			} else {
				width := celtBands[i+1] - celtBands[i]
				v[i] = f.channels * width * int(celtAllocationVectors[index][i]) << f.lm >> 2
			}
			if v[i] > 0 {
				v[i] = max(0, v[i]+trim[i])
			}
			if index > 0 {
				v[i] += a.boosts[i]
			}
		}
		return
	}
	lo, hi := 0, len(celtAllocationVectors)
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		v := vector(mid)
		if clampCELTAllocation(f, &v, &threshold, &a.caps) > total {
			hi = mid
		} else {
			lo = mid
		}
	}

	// Interpolate between the vectors with six bits of precision.
	lower, upper := vector(lo), vector(hi)
	interpolate := func(weight int) (v [celtBandCount]int) {
		for i := f.start; i < f.end; i++ {
			v[i] = lower[i] + weight*max(0, upper[i]-lower[i])>>6
		}
		return
	}
	lo, hi = 0, 64
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		v := interpolate(mid)
		if clampCELTAllocation(f, &v, &threshold, &a.caps) > total {
			hi = mid
		} else {
			lo = mid
		}
	}
	out.pulses = interpolate(lo)
	used := clampCELTAllocation(f, &out.pulses, &threshold, &a.caps)

	// Skip bands from high to low, reclaiming their PVQ bits. A boosted
	// band (and the first band) must never be skipped.
	out.codedBands = f.end
	for {
		i := out.codedBands - 1
		if i <= skipStart {
			total += skipReserve
			break
		}
		width := celtBands[i+1] - celtBands[i]
		span := celtBands[i+1] - celtBands[f.start]
		left := total - used
		bits := out.pulses[i] + left/span*width + max(0, left%span-(span-width))
		if bits >= max(threshold[i], floor+celtBit) {
			if c.bit(out.codedBands <= requested.codedBands, 1) {
				break
			}
			used += celtBit
			bits -= celtBit
		}
		used -= out.pulses[i] + intensityReserve
		if intensityReserve > 0 {
			intensityReserve = celtLog2Frac[i-f.start]
		}
		out.pulses[i] = 0
		if bits >= floor {
			out.pulses[i] = floor
		}
		used += out.pulses[i] + intensityReserve
		out.codedBands--
	}

	if intensityReserve > 0 {
		intensity := min(max(requested.intensity, f.start), out.codedBands)
		out.intensity = f.start + int(c.uniform(uint32(intensity-f.start), uint32(out.codedBands+1-f.start)))
	}
	if out.intensity <= f.start {
		total += dualReserve
	} else if dualReserve > 0 {
		out.dualStereo = c.bit(requested.dualStereo, 1)
	}

	// Distribute the remaining budget uniformly per coefficient, with the
	// remainder assigned to the lowest frequency coefficients first.
	left := total - used
	span := celtBands[out.codedBands] - celtBands[f.start]
	perCoeff, remainder := left/span, left%span
	for i := f.start; i < out.codedBands; i++ {
		width := celtBands[i+1] - celtBands[i]
		extra := min(remainder, width)
		out.pulses[i] += perCoeff*width + extra
		remainder -= extra
	}

	out.split(f, &a.caps)
	return
}

// clampCELTAllocation applies the PVQ threshold above the highest coded
// band and limits every band to its maximum useful bit budget.
func clampCELTAllocation(f celtFrame, v, threshold, caps *[celtBandCount]int) (sum int) {
	coded := false
	floor := f.channels * celtBit
	for i := f.end - 1; i >= f.start; i-- {
		if coded || v[i] >= threshold[i] {
			coded = true
			v[i] = min(v[i], caps[i])
		} else if v[i] >= floor {
			v[i] = floor
		} else {
			v[i] = 0
		}
		sum += v[i]
	}
	return
}

// split separates fine energy from spectral bits, carrying unused bits above
// the cap to later bands. The remaining balance is consumed by PVQ.
func (a *celtBitAllocation) split(f celtFrame, caps *[celtBandCount]int) {
	floor := f.channels * celtBit
	for i := f.start; i < a.codedBands; i++ {
		n := (celtBands[i+1] - celtBands[i]) << f.lm
		bits := a.pulses[i] + a.balance
		excess := max(0, bits-floor)
		if n > 1 {
			excess = max(0, bits-caps[i])
			bits -= excess
			den := f.channels * n
			if f.channels == 2 && n > 2 && !a.dualStereo && i < a.intensity {
				den++ // extra stereo degree of freedom
			}
			logN := den * (celtLogN[i] + f.lm*celtBit)
			offset := logN/2 - den*21
			if n == 2 {
				offset += den * celtBit / 4
			}
			if bits+offset < den*2*celtBit {
				offset += logN / 4
			} else if bits+offset < den*3*celtBit {
				offset += logN / 8
			}
			a.fine[i] = min(celtMaxFineBits, bits/floor, max(0, bits+offset+den*celtBit/2)/(den*celtBit))
			a.finePriority[i] = a.fine[i]*den*celtBit >= bits+offset
			a.pulses[i] = bits - a.fine[i]*floor
		} else {
			// A single coefficient needs only a sign bit per channel.
			a.pulses[i] = bits - excess
			a.finePriority[i] = true
		}
		if excess > 0 {
			extra := min(excess/floor, celtMaxFineBits-a.fine[i])
			a.fine[i] += extra
			a.finePriority[i] = extra*floor >= excess-a.balance
			excess -= extra * floor
		}
		a.balance = excess
	}
	for i := a.codedBands; i < f.end; i++ {
		a.fine[i] = a.pulses[i] / floor
		a.pulses[i] = 0
		a.finePriority[i] = a.fine[i] < 1
	}
}
