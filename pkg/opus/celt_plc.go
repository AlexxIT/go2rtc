package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// concealHighBand synthesizes the missing CELT layer of a Hybrid frame.
// Use decaying spectral noise and advance the MDCT overlap, de-emphasis
// and energy prediction history, whether SILK was concealed or recovered
// from LBRR. This is not the pitch-based PLC path for CELT-only packets.
func (s *celtDecoder) concealHighBand(f celtFrame, low []int16) {
	decay := int32(1536)
	if s.lossDuration != 0 {
		decay = 512
	}
	var spectrum celtSpectrum
	for c := 0; c < f.channels; c++ {
		for i := f.start; i < f.end; i++ {
			s.energy[c][i] = max(s.background[c][i], s.energy[c][i]-decay)
			x := spectrum.coefficients[c][celtBands[i]<<f.lm : celtBands[i+1]<<f.lm]
			for j := range x {
				s.seed = 1664525*s.seed + 1013904223
				x[j] = float32(int32(s.seed) >> 20)
			}
			celtNormalizeBand(x, 1)
		}
	}
	// For mono, keep the other channel's previous energy until inter prediction
	// merges both histories, just as the reference decoder does.
	s.lossDuration = min(10000, s.lossDuration+(1<<f.lm))

	var pcm [2][960]float32
	s.mdct.synthesize(f, celtHeader{}, &spectrum, &s.energy, &pcm)
	s.filter.processMix(f, celtHeader{}, &pcm, low, low)
}

// recoverEnergy limits the inter prediction after a lost CELT layer.
// As in libopus, continue a falling energy trend or take the minimum of
// the recent estimates to avoid amplifying a stale spectral envelope.
func (s *celtDecoder) recoverEnergy(f celtFrame) {
	missing := int32(min(10, s.lossDuration>>f.lm))
	safety := int32(0)
	switch f.lm {
	case 0:
		safety = 1536
	case 1:
		safety = 512
	}

	for i := f.start; i < f.end; i++ {
		if f.channels == 1 {
			s.energy[0][i] = max(s.energy[0][i], s.energy[1][i])
		}
		for c := 0; c < f.channels; c++ {
			e, p1, p2 := s.energy[c][i], s.prev1[c][i], s.prev2[c][i]
			if e < max(p1, p2) {
				slope := max(p1-e, (p2-e)>>1)
				e = max(-20<<10, e-max(0, (1+missing)*slope))
			} else {
				e = min(e, p1, p2)
			}
			s.energy[c][i] = e - safety
		}
		if f.channels == 1 {
			// Coarse energy decoding also merges the channel histories.
			s.energy[1][i] = s.energy[0][i]
		}
	}
}
