package opus

// celtTransientDetector tracks the recent energy of 2.5 ms blocks at the
// input sample rate. Channels are independent so an attack on either channel
// can select short MDCT blocks for the entire frame.
type celtTransientDetector struct {
	energy [2]float64
}

func (s *celtTransientDetector) detect(pcm []int16, channels int) bool {
	// The public encoder always processes 20 ms frames.
	block := len(pcm) / (8 * channels)
	transient := false
	for c := 0; c < channels; c++ {
		peak := s.energy[c]
		for b := 0; b < 8; b++ {
			var sum float64
			for i := 0; i < block; i++ {
				x := float64(pcm[(b*block+i)*channels+c])
				sum += x * x
			}
			energy := sum / float64(block)
			// Require a 9 dB rise above the recent envelope. The noise floor
			// avoids switching blocks for tiny fluctuations around silence.
			if energy > 8*max(peak, 64*64) {
				transient = true
			}
			peak = max(energy, .75*peak)
		}
		s.energy[c] = peak
	}
	return transient
}
