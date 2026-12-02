package pcm

// resample converts mono PCM between sample rates, preserving fractional
// phase and partial samples across packet boundaries.
func resample(srcRate, dstRate uint32) func([]int16) []int16 {
	in, out := int64(srcRate), int64(dstRate)

	var phase int64

	// Upsampling: repeat input samples to fill output intervals.
	if out >= in {
		return func(src []int16) []int16 {
			dst := make([]int16, 0, (int64(len(src))*out+phase)/in)

			for _, sample := range src {
				phase += out

				// Emit one sample for each complete output interval.
				for phase >= in {
					dst = append(dst, sample)
					phase -= in
				}
			}

			return dst
		}
	}

	// Downsampling: average input samples weighted by their overlap
	// with the output interval.
	var sum int64

	return func(src []int16) []int16 {
		dst := make([]int16, 0, (int64(len(src))*out+phase)/in)

		for _, sample := range src {
			// Accumulate samples until the output interval is complete.
			if phase+out < in {
				phase += out
				sum += int64(sample) * out
				continue
			}

			// Use the part of the current sample that completes the interval.
			width := in - phase
			sum += int64(sample) * width

			dst = append(dst, int16(sum/in))

			// Carry the remaining part into the next output interval.
			phase = out - width
			sum = int64(sample) * phase
		}

		return dst
	}
}
