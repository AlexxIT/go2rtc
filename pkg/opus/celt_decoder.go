package opus

import "errors"

type celtDecoder struct {
	energy, prev1, prev2 celtEnergy
	mdct                 celtMDCTState
	filter               celtPostfilterState
	seed                 uint32
	channels             int
}

func (s *celtDecoder) decode(d *rangeDecoder, f celtFrame, dst []int16) error {
	return s.decodeMix(d, f, dst, nil)
}

func (s *celtDecoder) decodeMix(d *rangeDecoder, f celtFrame, dst, low []int16) error {
	if s.channels == 0 {
		s.channels = f.channels
		for c := range s.prev1 {
			for i := range s.prev1[c] {
				s.prev1[c][i], s.prev2[c][i] = -28<<10, -28<<10
			}
		}
	}

	h := decodeCELTHeader(d, f)
	var spectrum celtSpectrum
	decodeCELTSpectrum(d, f, h, &s.energy, &s.prev1, &s.prev2, s.seed, &spectrum)
	if d.failed || d.tell() > len(d.data)*8 {
		return errors.New("opus: invalid CELT frame")
	}
	s.seed = d.rng

	var pcm [2][960]float32
	s.mdct.synthesize(f, h, &spectrum, &s.energy, &pcm)
	s.filter.processMix(f, h, &pcm, dst, low)

	// The two preceding non-transient energy histories are used for
	// anti-collapse. Transients may only decrease the latest history.
	if f.channels == 1 {
		s.energy[1] = s.energy[0]
	}
	if !h.transient {
		s.prev2, s.prev1 = s.prev1, s.energy
	} else {
		for c := range s.prev1 {
			for i := range s.prev1[c] {
				s.prev1[c][i] = min(s.prev1[c][i], s.energy[c][i])
			}
		}
	}
	for c := range s.energy {
		for i := range s.energy[c] {
			if i < f.start || i >= f.end {
				s.energy[c][i] = 0
				s.prev1[c][i], s.prev2[c][i] = -28<<10, -28<<10
			}
		}
	}
	return nil
}
