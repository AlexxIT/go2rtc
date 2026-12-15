package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// concealNoise advances CELT synthesis with decaying spectral noise. For
// Hybrid frames, low contains the recovered SILK layer; for CELT-only frames
// it is nil.
func (s *celtDecoder) concealNoise(f celtFrame, dst, low []int16) {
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
	if low != nil {
		s.filter.processMix(f, celtHeader{}, &pcm, dst, low)
	} else {
		// Noise PLC advances synthesis history without changing pitch filter
		// parameters or applying the comb filter to randomized excitation.
		s.filter.processNoise(f, &pcm, dst)
	}
}

// concealCELT splits a gap into the largest supported CELT frames that fit.
// This also handles non-power-of-two durations such as 7.5 or 15 ms.
func (d *Decoder) concealCELT(dst []int16) {
	s := &d.celt
	f := celtFrame{start: 0, end: s.end, channels: s.channels}
	if s.lossDuration == 0 {
		s.plcPitch = s.findPLCPitch()
	}
	for len(dst) != 0 {
		f.lm = 3
		for f.samples()*f.channels > len(dst) {
			f.lm--
		}
		n := f.samples() * f.channels
		// After 100 ms of loss, use noise rather than repeating stale pitch.
		if s.plcPitch != 0 && s.lossDuration < 40 {
			s.concealPitch(f, dst[:n])
		} else {
			s.plcPitch = 0
			s.concealNoise(f, dst[:n], nil)
		}
		dst = dst[n:]
	}
	d.finalRange = 0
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
