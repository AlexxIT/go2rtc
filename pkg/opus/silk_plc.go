package opus

// concealFEC approximates a missing internal SILK frame from the native
// channel history. Advance both the clipped LTP history and the gain-normalized
// LPC history so a later LBRR frame does not predict from stale samples.
// This is waveform extrapolation, not the reference SILK excitation PLC.
func (s *silkChannel) concealFEC(dst []int16, rate int, plc *pcmPLC) {
	h := &s.synthesis
	if plc.lost == 0 {
		plc.remember(h.output[:], rate, 1)
	}
	plc.conceal(dst, rate, 1)

	n := min(len(dst), len(h.output))
	copy(h.output[:], h.output[n:])
	copy(h.output[len(h.output)-n:], dst[len(dst)-n:])
	if h.gain != 0 {
		// Invert silkSynthesisPCM, retaining the current Q16 gain.
		for i, x := range dst[len(dst)-len(h.lpc):] {
			h.lpc[i] = silkSynthesisSaturate((int64(x) << 30) / int64(h.gain))
		}
	}
}
