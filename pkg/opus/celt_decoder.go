package opus

import "errors"

type celtDecoder struct {
	energy, prev1, prev2 celtEnergy
	background           celtEnergy
	mdct                 celtMDCTState
	filter               celtPostfilterState
	seed                 uint32
	channels, end        int
	lossDuration         int // consecutive lost short blocks (2.5 ms)
	plcPitch             int
	plcLPC               [2][celtPLCOrder]float64
}

func (s *celtDecoder) decode(d *rangeDecoder, f celtFrame, dst []int16) error {
	return s.decodeMix(d, f, dst, nil)
}

func (s *celtDecoder) decodeMix(d *rangeDecoder, f celtFrame, dst, low []int16) error {
	if s.channels == 0 {
		for c := range s.prev1 {
			for i := range s.prev1[c] {
				s.prev1[c][i], s.prev2[c][i] = -28<<10, -28<<10
			}
		}
	}

	// The API follows the packet channel count, unlike libopus's fixed
	// output count. Downmix the linear synthesis history, or duplicate it
	// when expanding to stereo. Energy prediction is merged by the entropy
	// decoder, not by averaging the log energies here.
	if s.channels == 2 && f.channels == 1 {
		for i := range s.mdct.tail[0] {
			s.mdct.tail[0][i] = .5 * (s.mdct.tail[0][i] + s.mdct.tail[1][i])
		}
		for i := range s.filter.history[0] {
			s.filter.history[0][i] = .5 * (s.filter.history[0][i] + s.filter.history[1][i])
		}
		s.filter.memory[0] = .5 * (s.filter.memory[0] + s.filter.memory[1])
	} else if s.channels == 1 && f.channels == 2 {
		s.mdct.tail[1] = s.mdct.tail[0]
		s.filter.history[1] = s.filter.history[0]
		s.filter.memory[1] = s.filter.memory[0]
	}
	s.channels, s.end = f.channels, f.end

	h := decodeCELTHeader(d, f)
	if s.lossDuration != 0 && !h.intra {
		s.recoverEnergy(f)
	}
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
	// Slowly raise the noise floor, including the duration of the loss,
	// but follow decreases immediately.
	increase := int32(min(160, s.lossDuration+(1<<f.lm)))
	for c := range s.energy {
		for i := range s.energy[c] {
			s.background[c][i] = min(s.background[c][i]+increase, s.energy[c][i])
			if i < f.start || i >= f.end {
				s.energy[c][i] = 0
				s.prev1[c][i], s.prev2[c][i] = -28<<10, -28<<10
			}
		}
	}
	s.lossDuration = 0
	s.plcPitch = 0
	return nil
}
