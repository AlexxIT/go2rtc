package opus

// quantizeSILKGains chooses the gain symbols for an independent 20 ms
// frame. target contains the desired linear gains in Q16. The first symbol
// is absolute, the remaining three are delta-coded. Return the actual gains
// for excitation quantization and the last index for the next frame.
func quantizeSILKGains(target [4]int32, previous int) (symbols [4]int, gains [4]int32, last int) {
	for i, desired := range target {
		// Compare gain ratios rather than absolute differences: gain levels
		// are logarithmically spaced. Cross multiplication avoids logarithms.
		want := int64(max(1, desired))
		first, end := 0, len(silkDeltaGainICDF)-1
		if i == 0 {
			// An independent gain may decrease by at most 16 indices.
			first, end = max(0, previous-16), 63
		}

		var bestNum, bestDen int64
		bestProb := 0
		for symbol := first; symbol <= end; symbol++ {
			index, prob := symbol, 0
			if i != 0 {
				index = silkDeltaGainIndex(previous, symbol)
				// Prefer the cheaper symbol when multiple deltas have the
				// same error (in particular at the ends of the scale).
				prob = 256
				if symbol != 0 {
					prob = int(silkDeltaGainICDF[symbol-1])
				}
				prob -= int(silkDeltaGainICDF[symbol])
			}
			gain := silkGainQ16(index)
			num, den := max(want, int64(gain)), min(want, int64(gain))
			a, b := num*bestDen, bestNum*den
			if bestDen == 0 || a < b || a == b && prob > bestProb {
				bestNum, bestDen, bestProb = num, den, prob
				symbols[i], gains[i], last = symbol, gain, index
			}
		}
		previous = last
	}
	return
}
