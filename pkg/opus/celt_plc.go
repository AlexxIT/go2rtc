package opus

// See celt_energy_tables.go for the libopus copyright and license notice.

// concealHighBand synthesizes the missing CELT layer of a mono Hybrid FEC
// frame. Hybrid LBRR carries SILK only, so use decaying spectral noise and
// advance the MDCT overlap, de-emphasis and energy prediction history.
// This is the first-loss noise-based PLC path, not general CELT PLC.
func (s *celtDecoder) concealHighBand(f celtFrame, low []int16) {
	var spectrum celtSpectrum
	for i := f.start; i < f.end; i++ {
		s.energy[0][i] = max(s.background[0][i], s.energy[0][i]-1536)
		x := spectrum.coefficients[0][celtBands[i]<<f.lm : celtBands[i+1]<<f.lm]
		for j := range x {
			s.seed = 1664525*s.seed + 1013904223
			x[j] = float32(int32(s.seed) >> 20)
		}
		celtNormalizeBand(x, 1)
	}
	s.energy[1] = s.energy[0]

	var pcm [2][960]float32
	s.mdct.synthesize(f, celtHeader{}, &spectrum, &s.energy, &pcm)
	s.filter.processMix(f, celtHeader{}, &pcm, low, low)
}
