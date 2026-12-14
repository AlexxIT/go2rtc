package opus

import "errors"

// celtFrameEncoder encodes one CELT-only frame into a fixed-size Opus packet.
// The caller selects the TOC, packet size and long/short blocks. Channel count
// must remain fixed for the lifetime of the encoder.
type celtFrameEncoder struct {
	analysis celtAnalysisState
	energy   celtEnergy
	seed     uint32
	channels int
}

func (s *celtFrameEncoder) encode(dst []byte, toc byte, pcm []int16, transient bool) error {
	f, ok := celtFrameFromTOC(toc)
	if !ok || f.start != 0 || toc&3 != 0 || len(pcm) != f.samples()*f.channels/max(1, s.analysis.upsample) || len(dst) < 3 || len(dst) > 1276 {
		return errors.New("opus: invalid CELT encoder frame")
	}
	if s.channels != 0 && s.channels != f.channels {
		return errors.New("opus: CELT encoder channel count changed")
	}

	// Keep the previous prediction and overlap if the packet cannot fit.
	next := *s
	var packet [1276]byte
	packet[0] = toc
	e := newRangeEncoder(packet[1:len(dst)])
	next.encodeFrame(&e, f, pcm, transient)
	if e.tell() > len(e.data)*8 {
		return errRangeEncoderOverflow
	}
	if err := e.finish(); err != nil {
		return err
	}
	next.channels, next.seed = f.channels, e.rng
	*s = next
	copy(dst, packet[:len(dst)])
	return nil
}

func (s *celtFrameEncoder) encodeFrame(e *rangeEncoder, f celtFrame, pcm []int16, transient bool) {
	budget := len(e.data) * 8
	// Silence must include the overlap and pre-emphasis history, not just
	// the current input. A silent packet still advances that history.
	silence := s.analysis.pitch.current.gain == 0
	for _, v := range pcm {
		silence = silence && v == 0
	}
	for c := 0; c < f.channels; c++ {
		silence = silence && s.analysis.memory[c] == 0
		for _, v := range s.analysis.overlap[c] {
			silence = silence && v == 0
		}
	}
	e.encodeBit(silence, 15)
	if silence {
		if s.analysis.pitch.enabled {
			for c := range s.analysis.pitch.history {
				history := s.analysis.pitch.history[c][:]
				copy(history, history[f.samples():])
				clear(history[len(history)-f.samples():])
			}
		}
		for c := range s.energy {
			for i := range s.energy[c] {
				s.energy[c][i] = -28 << 10
			}
		}
	} else {
		// Reserve enough bits for the pitch header and avoid filtering attacks.
		// The prefilter is only enabled for 20 ms frames with a useful budget.
		headerBits := 0
		if e.tell()+16 <= budget {
			headerBits = 1
		}
		transient = transient && f.lm > 0 && e.tell()+headerBits+3 <= budget
		allowPitch := !transient && f.lm == 3 && budget >= 320*f.channels
		var spectrum celtSpectrum
		var target celtEnergy
		pitch := s.analysis.analyze(f, transient, pcm, &spectrum, &target, allowPitch)
		encodeCELTPitch(e, pitch)
		transient = transient && f.lm > 0 && e.tell()+3 <= budget
		if f.lm > 0 && e.tell()+3 <= budget {
			e.encodeBit(transient, 3)
		}
		intra := s.channels == 0 && e.tell()+3 <= budget
		if e.tell()+3 <= budget {
			e.encodeBit(intra, 3)
		}

		residual := encodeCELTCoarseEnergy(e, f, intra, &target, &s.energy)
		var tfFlags [celtBandCount]bool
		if transient {
			// Keep the short blocks instead of recombining them into a
			// single long block in the time-frequency stage.
			for i := f.start; i < f.end; i++ {
				tfFlags[i] = true
			}
		}
		tf := encodeCELTTimeFrequency(e, f, transient, tfFlags, false)
		a := encodeCELTAllocation(e, f, transient, celtAllocation{spread: celtSpreadNormal, trim: 5})
		b := encodeCELTBitAllocation(e, f, a, f.end, f.end, false)
		encodeCELTFineEnergy(e, f, &b, &s.energy, &residual)
		total := budget * celtBit
		if a.antiCollapse {
			total -= celtBit
		}
		codeCELTBands(celtBandCoder{e: e, spread: a.spread, seed: s.seed}, f, transient, tf, &b, total, &spectrum)
		if a.antiCollapse {
			e.rawBits(0, 1)
		}
		finalizeCELTEnergyEncoding(e, f, &b, &s.energy, &residual)
	}

	if f.channels == 1 {
		s.energy[1] = s.energy[0]
	}
	for c := range s.energy {
		clear(s.energy[c][f.end:])
	}
}
