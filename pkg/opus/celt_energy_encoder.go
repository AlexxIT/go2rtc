package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// encodeCELTLaplace writes a signed energy delta, returning the actual
// symbol when the requested magnitude exceeds the model's finite tail.
func encodeCELTLaplace(e *rangeEncoder, delta int, zero, decay uint32) int {
	const total = 32768
	if delta == 0 {
		e.encode(0, zero, total)
		return 0
	}

	negative := delta < 0
	// No model can represent a magnitude greater than half its total.
	magnitude := min(max(delta, -total/2), total/2)
	if negative {
		magnitude = -magnitude
	}

	low := zero
	width := ((total - 32 - zero) * (16384 - decay) >> 15) + 1
	i := 1
	for i < magnitude && width > 1 {
		low += 2 * width
		width = ((2*width - 2) * decay >> 15) + 1
		i++
	}
	if width == 1 {
		// The remaining symbols have unit probability, alternating signs.
		last := int(total - low - 1)
		if !negative {
			last--
		}
		extra := min(magnitude-i, last/2)
		i += extra
		low += uint32(2 * extra)
	}
	if negative {
		i = -i
	} else {
		low += width
	}
	e.encode(low, min(low+width, total), total)
	return i
}

// encodeCELTCoarseEnergy quantizes log amplitudes in one-bit steps. The
// intra flag has already been written by the caller, just as it has been
// read by the decoder. energy is the reconstructed previous-frame history
// on entry and the reconstructed coarse energy on return. The residual is
// retained in Q10 for the fine energy stage.
func encodeCELTCoarseEnergy(e *rangeEncoder, f celtFrame, intra bool, target, energy *celtEnergy) (residual celtEnergy) {
	p, model := newCELTCoarsePredictor(f, intra)
	if f.channels == 1 {
		for i := f.start; i < f.end; i++ {
			energy[0][i] = max(energy[0][i], energy[1][i])
		}
	}

	budget := len(e.data) * 8
	// Limit abrupt decreases and reserve some bits for the remaining bands.
	// This is an encoder decision, not part of the bitstream syntax.
	maxDecay := int32(16 << 10)
	if f.end-f.start > 10 {
		maxDecay = min(maxDecay, int32(len(e.data))<<7)
	}
	for i := f.start; i < f.end; i++ {
		for c := 0; c < f.channels; c++ {
			x := target[c][i]
			prediction := p.predict(c, energy[c][i])
			delta := int(((int64(x) << 7) - prediction + (1 << 16)) >> 17)
			bound := max(-28<<10, energy[c][i]-maxDecay)
			if delta < 0 && x < bound {
				delta = min(0, delta+int((int64(bound)-int64(x))>>10))
			}

			remaining := budget - e.tell()
			if i != f.start {
				left := remaining - 3*f.channels*(f.end-i)
				if left < 24 {
					delta = min(delta, 1)
				}
				if left < 16 {
					delta = max(delta, -1)
				}
			}
			switch {
			case remaining >= 15:
				delta = encodeCELTLaplace(e, delta, uint32(model[i][0])<<7, uint32(model[i][1])<<6)
			case remaining >= 2:
				delta = min(max(delta, -1), 1)
				e.encodeICDF(delta<<1^delta>>31, []uint8{2, 1, 0}, 2)
			case remaining == 1:
				delta = min(max(delta, -1), 0)
				e.encodeBit(delta < 0, 1)
			default:
				delta = -1
			}

			energy[c][i] = p.update(c, delta, prediction)
			residual[c][i] = x - energy[c][i]
		}
	}
	return
}

// encodeCELTFineEnergy quantizes the residual within the coarse energy step.
// The caller has already reserved these raw bits in the band allocation.
func encodeCELTFineEnergy(e *rangeEncoder, f celtFrame, a *celtBitAllocation, energy, residual *celtEnergy) {
	for i := f.start; i < f.end; i++ {
		n := a.fine[i]
		if n == 0 {
			continue
		}

		for c := 0; c < f.channels; c++ {
			q := (min(max(residual[c][i], -512), 511) + 512) >> (10 - n)
			e.rawBits(uint32(q), n)
			offset := ((q<<10)+512)>>n - 512
			energy[c][i] += offset
			residual[c][i] -= offset
		}
	}
}

// finalizeCELTEnergyEncoding spends any remaining bits after PVQ and
// anti-collapse, in the same priority order as finalizeCELTEnergy.
func finalizeCELTEnergyEncoding(e *rangeEncoder, f celtFrame, a *celtBitAllocation, energy, residual *celtEnergy) {
	remaining := len(e.data)*8 - e.tell()
	for _, priority := range [...]bool{false, true} {
		for i := f.start; i < f.end && remaining >= f.channels; i++ {
			n := a.fine[i]
			if n >= celtMaxFineBits || a.finePriority[i] != priority {
				continue
			}

			for c := 0; c < f.channels; c++ {
				var q int32
				if residual[c][i] >= 0 {
					q = 1
				}
				e.rawBits(uint32(q), 1)
				offset := ((q << 10) - 512) >> (n + 1)
				energy[c][i] += offset
				residual[c][i] -= offset
			}
			remaining -= f.channels
		}
	}
}
