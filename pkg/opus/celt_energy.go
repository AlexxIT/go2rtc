package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// CELT energies are base-2 logarithms relative to the per-band mean, in Q10.
// The previous frame's *final* energy is the input to inter prediction.
type celtEnergy [2][celtBandCount]int32

// Keep the encoder and decoder on the same fixed-point prediction path.
type celtCoarsePredictor struct {
	alpha, beta int64
	prev        [2]int64 // within-frame prediction, Q17
}

func newCELTCoarsePredictor(f celtFrame, intra bool) (p celtCoarsePredictor, model *[celtBandCount][2]uint8) {
	p.alpha = [...]int64{29440, 26112, 21248, 16384}[f.lm]
	p.beta = [...]int64{30147, 22282, 12124, 6554}[f.lm]
	model = &celtEnergyModel[f.lm][0]
	if intra {
		p.alpha, p.beta = 0, 4915
		model = &celtEnergyModel[f.lm][1]
	}
	return
}

func (p *celtCoarsePredictor) predict(c int, old int32) int64 {
	return ((p.alpha*int64(max(old, -9<<10)) + 128) >> 8) + p.prev[c]
}

func (p *celtCoarsePredictor) update(c, delta int, prediction int64) int32 {
	q := int64(delta) << 10
	v := prediction + (q << 7)
	p.prev[c] += (q << 7) - p.beta*((q+128)>>8)
	return int32(min(max((v+64)>>7, -28<<10), 32767))
}

// decodeCELTCoarseEnergy implements RFC 6716 section 4.3.2.1. Bands are
// decoded in frequency order, interleaving the channels within each band.
// Fine energy and the end-of-frame history update are separate stages.
func decodeCELTCoarseEnergy(d *rangeDecoder, f celtFrame, intra bool, energy *celtEnergy) {
	p, model := newCELTCoarsePredictor(f, intra)

	if f.channels == 1 {
		for i := f.start; i < f.end; i++ {
			energy[0][i] = max(energy[0][i], energy[1][i])
		}
	}

	budget := len(d.data) * 8
	for i := f.start; i < f.end; i++ {
		for c := 0; c < f.channels; c++ {
			var delta int
			switch remaining := budget - d.tell(); {
			case remaining >= 15:
				delta = decodeCELTLaplace(d, uint32(model[i][0])<<7, uint32(model[i][1])<<6)
			case remaining >= 2:
				s := d.decodeICDF([]uint8{2, 1, 0}, 2)
				delta = (s >> 1) ^ -(s & 1)
			case remaining == 1:
				if d.decodeBit(1) {
					delta = -1
				}
			default:
				delta = -1
			}

			energy[c][i] = p.update(c, delta, p.predict(c, energy[c][i]))
		}
	}
}

// decodeCELTLaplace decodes a signed energy delta from the CELT probability
// model (Q15). Every tail symbol has at least one unit of probability.
func decodeCELTLaplace(d *rangeDecoder, zero, decay uint32) int {
	const total = 32768
	symbol := d.decode(total)
	if symbol < zero {
		d.update(0, zero, total)
		return 0
	}

	low := zero
	width := ((total - 32 - zero) * (16384 - decay) >> 15) + 1
	magnitude := 1
	for width > 1 && symbol >= low+2*width {
		low += 2 * width
		width = ((2*width - 2) * decay >> 15) + 1
		magnitude++
	}
	if width == 1 {
		extra := (symbol - low) / 2
		magnitude += int(extra)
		low += 2 * extra
	}

	// Negative values occupy the first half of each magnitude interval.
	if symbol < low+width {
		magnitude = -magnitude
	} else {
		low += width
	}
	d.update(low, min(low+width, total), total)
	return magnitude
}

// decodeCELTFineEnergy refines the coarse log energies with raw bits, before
// decoding the PVQ vectors (RFC 6716 section 4.3.2.2).
func decodeCELTFineEnergy(d *rangeDecoder, f celtFrame, a *celtBitAllocation, energy *celtEnergy) {
	for i := f.start; i < f.end; i++ {
		n := a.fine[i]
		if n == 0 {
			continue
		}

		for c := 0; c < f.channels; c++ {
			q := int32(d.rawBits(n))
			energy[c][i] += ((q<<10)+512)>>n - 512
		}
	}
}

// finalizeCELTEnergy uses the bits remaining after PVQ and anti-collapse.
// Each eligible band receives at most one extra bit per channel, starting
// with priority zero. The allocation itself is not changed.
func finalizeCELTEnergy(d *rangeDecoder, f celtFrame, a *celtBitAllocation, energy *celtEnergy) {
	remaining := len(d.data)*8 - d.tell()
	for _, priority := range [...]bool{false, true} {
		for i := f.start; i < f.end && remaining >= f.channels; i++ {
			n := a.fine[i]
			if n >= celtMaxFineBits || a.finePriority[i] != priority {
				continue
			}

			for c := 0; c < f.channels; c++ {
				q := int32(d.rawBits(1))
				energy[c][i] += ((q << 10) - 512) >> (n + 1)
			}
			remaining -= f.channels
		}
	}
}
