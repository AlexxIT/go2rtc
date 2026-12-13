package pcm

// Resample converts interleaved mono or stereo PCM between sample rates.
// Phase and partial output samples are retained across packet boundaries.
// Input packets must contain complete audio frames.
func Resample(srcRate, dstRate uint32, channels int) func([]int16) []int16 {
	if srcRate == 0 || dstRate == 0 || channels < 1 || channels > 2 {
		return nil
	}

	in, out := int64(srcRate), int64(dstRate)
	var phase int64

	// Upsampling: repeat input frames to fill output intervals.
	if out >= in {
		return func(src []int16) []int16 {
			frames := len(src) / channels
			dst := make([]int16, 0, (int64(frames)*out+phase)/in*int64(channels))

			for i := 0; i < frames*channels; i += channels {
				frame := src[i : i+channels]
				phase += out
				for phase >= in {
					dst = append(dst, frame...)
					phase -= in
				}
			}
			return dst
		}
	}

	// Keep the mono downsampling loop free of per-channel indexing.
	if channels == 1 {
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

	// Stereo downsampling: both channels share the phase, but each has
	// its own weighted sum. Operate directly on interleaved frames.
	var sumL, sumR int64

	return func(src []int16) []int16 {
		dst := make([]int16, 0, (int64(len(src)/2)*out+phase)/in*2)

		for i := 0; i+1 < len(src); i += 2 {
			left, right := int64(src[i]), int64(src[i+1])
			if phase+out < in {
				phase += out
				sumL += left * out
				sumR += right * out
				continue
			}

			width := in - phase
			dst = append(dst, int16((sumL+left*width)/in), int16((sumR+right*width)/in))

			phase = out - width
			sumL, sumR = left*phase, right*phase
		}
		return dst
	}
}
