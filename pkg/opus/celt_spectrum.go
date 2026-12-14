package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

type celtSpectrum struct {
	coefficients [2][960]float32 // normalized, in frequency order
	collapse     [2][celtBandCount]uint32
}

// decodeCELTSpectrum consumes all CELT spectral symbols, including the final
// energy bits. For hybrid frames d already contains the SILK range state.
// prev1 and prev2 are the two preceding non-transient energy histories.
// seed is the previous frame's final range; the caller owns frame history.
func decodeCELTSpectrum(d *rangeDecoder, f celtFrame, h celtHeader, energy, prev1, prev2 *celtEnergy, seed uint32, out *celtSpectrum) {
	*out = celtSpectrum{}
	if h.silence {
		for c := 0; c < f.channels; c++ {
			for i := 0; i < celtBandCount; i++ {
				energy[c][i] = -28 << 10
			}
		}
		return
	}

	decodeCELTCoarseEnergy(d, f, h.intra, energy)
	tf := decodeCELTTimeFrequency(d, f, h.transient)
	a := decodeCELTAllocation(d, f, h.transient)
	b := decodeCELTBitAllocation(d, f, a)
	decodeCELTFineEnergy(d, f, &b, energy)

	total := len(d.data) * 8 * celtBit
	if a.antiCollapse {
		total -= celtBit
	}
	seed = decodeCELTBands(d, f, h.transient, tf, a.spread, &b, total, seed, out)

	anti := a.antiCollapse && d.rawBits(1) != 0
	finalizeCELTEnergy(d, f, &b, energy)
	if anti {
		celtAntiCollapse(f, out, energy, prev1, prev2, &b, seed)
	}
}

// decodeCELTBands apportions the remaining budget across successive bands.
// Folding uses normalized spectra separate from the reconstructed channels.
func decodeCELTBands(d *rangeDecoder, f celtFrame, transient bool, tf [celtBandCount]int, spread int, a *celtBitAllocation, total int, seed uint32, out *celtSpectrum) uint32 {
	blocks := 1
	if transient {
		blocks <<= f.lm
	}
	var norm [2][960]float32
	p := celtPartitionDecoder{d: d, spread: spread, seed: seed}
	base := celtBands[f.start] << f.lm
	balance, lowbandOffset := a.balance, 0
	updateLowband, dual := true, a.dualStereo
	for i := f.start; i < f.end; i++ {
		start, end := celtBands[i]<<f.lm, celtBands[i+1]<<f.lm
		n := end - start
		tell := d.tellFrac()
		if i != f.start {
			balance -= tell
		}
		p.band, p.remaining = i, total-tell-1
		budget := 0
		if i < a.codedBands {
			budget = max(0, min(16383, p.remaining+1, a.pulses[i]+balance/min(3, a.codedBands-i)))
		}

		if (start-n >= base || i == f.start+1) && (updateLowband || lowbandOffset == 0) {
			lowbandOffset = i
		}
		// The first hybrid band can be narrower than the second. Extend its
		// folding data with a copy of its tail, as in the reference decoder.
		if i == f.start+1 {
			first := start - base
			if n > first {
				copy(norm[0][start:end-first], norm[0][start-(n-first):start])
				if dual {
					copy(norm[1][start:end-first], norm[1][start-(n-first):start])
				}
			}
		}

		var low [2][]float32
		mask := uint32(1<<blocks) - 1
		xMask, yMask := mask, mask
		if lowbandOffset != 0 && (spread != celtSpreadAggressive || blocks > 1 || tf[i] < 0) {
			offset := max(base, (celtBands[lowbandOffset]<<f.lm)-n)
			low[0], low[1] = norm[0][offset:offset+n], norm[1][offset:offset+n]
			xMask, yMask = 0, 0
			for j := f.start; j < i; j++ {
				if celtBands[j+1]<<f.lm > offset && celtBands[j]<<f.lm < offset+n {
					xMask |= out.collapse[0][j]
					yMask |= out.collapse[f.channels-1][j]
				}
			}
		}
		if dual && i == a.intensity {
			dual = false
			for j := base; j < start; j++ {
				norm[0][j] = (norm[0][j] + norm[1][j]) * .5
			}
		}

		x, y := out.coefficients[0][start:end], out.coefficients[1][start:end]
		var folded [2][]float32
		if i+1 < f.end {
			folded[0], folded[1] = norm[0][start:end], norm[1][start:end]
		}
		if dual {
			xMask = p.decodeBand(x, low[0], folded[0], budget/2, f.lm, blocks, tf[i], 1, xMask)
			yMask = p.decodeBand(y, low[1], folded[1], budget/2, f.lm, blocks, tf[i], 1, yMask)
		} else {
			if f.channels == 2 {
				xMask = p.decodeStereoBand(x, y, low[0], folded[0], budget, f.lm, blocks, tf[i], xMask|yMask, i >= a.intensity)
			} else {
				xMask = p.decodeBand(x, low[0], folded[0], budget, f.lm, blocks, tf[i], 1, xMask|yMask)
			}
			yMask = xMask
		}
		out.collapse[0][i], out.collapse[f.channels-1][i] = xMask, yMask
		balance += a.pulses[i] + tell
		updateLowband = budget > n*celtBit
	}
	return p.seed
}

// celtAntiCollapse injects low-level noise into empty transient blocks.
// It operates on frequency-interleaved short MDCT coefficients.
func celtAntiCollapse(f celtFrame, out *celtSpectrum, energy, prev1, prev2 *celtEnergy, a *celtBitAllocation, seed uint32) {
	blocks := 1 << f.lm
	for i := f.start; i < f.end; i++ {
		width := celtBands[i+1] - celtBands[i]
		n := width * blocks
		depth := (1 + a.pulses[i]) / width >> f.lm
		threshold := .5 * math.Exp2(-float64(depth)/8)
		for c := 0; c < f.channels; c++ {
			mask := out.collapse[c][i]
			if mask == (1<<blocks)-1 {
				continue
			}
			p1, p2 := prev1[c][i], prev2[c][i]
			if f.channels == 1 {
				p1, p2 = max(p1, prev1[1][i]), max(p2, prev2[1][i])
			}
			diff := max(0, energy[c][i]-min(p1, p2))
			r := 2 * math.Exp2(-float64(diff)/1024)
			if f.lm == 3 {
				r *= math.Sqrt2
			}
			gain := float32(min(threshold, r) / math.Sqrt(float64(n)))
			x := out.coefficients[c][celtBands[i]*blocks : celtBands[i]*blocks+n]
			for k := 0; k < blocks; k++ {
				if mask&(1<<k) != 0 {
					continue
				}
				for j := k; j < n; j += blocks {
					seed = 1664525*seed + 1013904223
					x[j] = -gain
					if seed&0x8000 != 0 {
						x[j] = gain
					}
				}
			}
			celtNormalizeBand(x, 1)
		}
	}
}
