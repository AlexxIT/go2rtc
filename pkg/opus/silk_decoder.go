package opus

// silkChannel holds the prediction history of one SILK channel.
type silkChannel struct {
	gain, signal, lag int
	lsf               [16]int32
	valid             bool
	synthesis         silkSynthesis
	plc               silkPLC
	cng               silkCNG
}

// decode reads a regular or LBRR frame. A nil dst consumes redundancy
// without reconstructing PCM or touching the regular channel history.
func (s *silkChannel) decode(d *rangeDecoder, dst []int16, rate, subframes int, active, conditional, readScale bool) {
	previousSignal := s.signal
	signal, offset := decodeSILKFrameType(d, active)
	gains, gain := decodeSILKGains(d, signal, subframes, conditional, s.gain)
	indices := decodeSILKLSF(d, signal, rate == 16000, subframes)
	var ltp silkLTP
	if signal == silkVoiced {
		ltp, s.lag = decodeSILKLTP(d, rate, subframes, conditional && s.signal == silkVoiced, readScale, s.lag)
	}
	s.gain, s.signal = gain, signal

	var excitation [320]int32
	n := rate / 200 * subframes
	decodeSILKExcitation(d, excitation[:n], signal, offset)
	if dst == nil {
		return
	}

	order := 10
	if rate == 16000 {
		order = 16
	}
	lsf := reconstructSILKLSF(indices, rate == 16000)
	var previous []int32
	if s.valid {
		previous = s.lsf[:order]
	}
	a, b := silkFrameLPC(lsf[:order], previous, indices.interp)
	if s.plc.lost != 0 {
		// After loss, reduce LPC ringing and retain a little pitch
		// prediction across the voiced-to-unvoiced transition.
		silkPLCExpand(a[:order], 63570)
		silkPLCExpand(b[:order], 63570)
		if previousSignal == silkVoiced && signal != silkVoiced {
			for i := 0; i < 2; i++ {
				ltp.lags[i] = int((s.plc.pitch + 128) >> 8)
				ltp.coeffs[i][2] = 32
			}
		}
	}
	s.synthesis.synthesize(dst, excitation[:n], rate, gains, a, b, ltp, s.valid && indices.interp < 4)
	s.cng.decoded(lsf[:order], excitation[:n], rate, signal, gains)
	s.plc.decoded(dst, excitation[:n], rate, signal, gains, b, ltp)
	s.lsf, s.valid = lsf, true
}

type silkDecoder struct {
	channels    [2]silkChannel
	stereo      silkStereo
	rate, count int
}

// decode reads the SILK layer of one Opus frame, at its native rate.
// frames is the number of internal SILK frames (1..3); subframes is 2
// or 4. dst has rate/200*subframes*frames*channels samples, interleaved.
// The caller handles packet framing, resampling, loss and mode transitions.
func (s *silkDecoder) decode(d *rangeDecoder, dst []int16, rate, subframes, frames, channels int) {
	if s.rate != rate {
		*s = silkDecoder{rate: rate}
	}
	if s.count != channels {
		s.channels[1] = silkChannel{}
		s.stereo.weights = [2]int32{}
		s.stereo.side = 0
		s.count = channels
	}

	h := decodeSILKHeader(d, frames, channels)

	// LBRR precedes regular frames, interleaved by time and channel.
	// Use separate entropy history: no FEC recovery is performed here.
	var redundant [2]silkChannel
	for i := 0; i < frames; i++ {
		for ch := 0; ch < channels; ch++ {
			if h.lbrr[ch]&(1<<i) == 0 {
				continue
			}
			if channels == 2 && ch == 0 {
				decodeSILKStereoWeights(d)
				if h.lbrr[1]&(1<<i) == 0 {
					decodeSILKMidOnly(d)
				}
			}
			conditional := i > 0 && h.lbrr[ch]&(1<<(i-1)) != 0
			redundant[ch].decode(d, nil, rate, subframes, true, conditional, !conditional)
		}
	}

	n := rate / 200 * subframes
	for i := 0; i < frames; i++ {
		var mid, side [320]int16
		var weights [2]int32
		midOnly := channels == 1
		if channels == 2 {
			weights = decodeSILKStereoWeights(d)
			midOnly = h.vad[1]&(1<<i) == 0 && decodeSILKMidOnly(d)
		}
		s.channels[0].decode(d, mid[:n], rate, subframes, h.vad[0]&(1<<i) != 0, i != 0, i == 0)
		if midOnly {
			s.channels[1] = silkChannel{}
		} else {
			s.channels[1].decode(d, side[:n], rate, subframes, h.vad[1]&(1<<i) != 0, i != 0 && s.channels[1].valid, i == 0)
		}
		s.stereo.unmix(dst[i*n*channels:(i+1)*n*channels], mid[:n], side[:n], weights, rate, channels)
	}
}
