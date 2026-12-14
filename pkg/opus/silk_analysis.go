package opus

// analyzeSILKLPC estimates a 16th-order prediction filter for a mono
// wideband SILK frame (20 ms at 16 kHz). The coefficients use the same
// sign convention as the decoder: prediction = sum(a[k] * x[n-k-1]).
func analyzeSILKLPC(src *[320]int16) (lpc [16]float64) {
	// Taper the outer 2.5 ms on each side to reduce boundary effects.
	var samples [320]float64
	for i, v := range src {
		weight := min(40, i+1, len(src)-i)
		samples[i] = float64(v) * float64(weight) / 40
	}

	// Autocorrelation at lags 0 through 16.
	var corr [17]float64
	for lag := range corr {
		for i := lag; i < len(samples); i++ {
			corr[lag] += samples[i] * samples[i-lag]
		}
	}
	if corr[0] == 0 {
		return
	}

	// Add a small white noise floor to keep the correlation matrix
	// well-conditioned, even for silence-like or periodic signals.
	corr[0] *= 1.001

	// Levinson-Durbin recursion. Each reflection coefficient extends
	// the previous prediction filter by one tap.
	energy := corr[0]
	for i := range lpc {
		residual := corr[i+1]
		for j := 0; j < i; j++ {
			residual -= lpc[j] * corr[i-j]
		}
		reflection := max(-0.999, min(0.999, residual/energy))

		previous := lpc
		for j := 0; j < i; j++ {
			lpc[j] = previous[j] - reflection*previous[i-j-1]
		}
		lpc[i] = reflection
		energy *= 1 - reflection*reflection
	}
	return
}
