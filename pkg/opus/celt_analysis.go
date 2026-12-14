package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

// celtMDCT transforms N+120 overlapping time samples into N coefficients.
// The window and folding are the transpose of the decoder's overlap-add.
// Stride interleaves the coefficients of consecutive short blocks.
func celtMDCT(freq, pcm []float32, lm, stride int) {
	n := 120 << lm
	const half = celtOverlap / 2
	var folded [960]float32
	for i := 0; i < half; i++ {
		w0, w1 := celtWindow[i], celtWindow[celtOverlap-1-i]
		folded[half-1-i] = w1*pcm[celtOverlap-1-i] - w0*pcm[i]
		folded[n-half+i] = w1*pcm[n+i] + w0*pcm[n+celtOverlap-1-i]
	}
	copy(folded[half:n-half], pcm[celtOverlap:n])

	// The forward transform is the transpose of celtIMDCT, scaled by 2/N.
	// Reverse the packing and unpacking, keeping the same FFT and rotations.
	m := n / 2
	var input, output [480]complex128
	rot := &celtMDCTRotations[lm]
	for i := 0; i < m; i++ {
		input[i] = complex(float64(folded[n-1-2*i]), float64(folded[2*i])) * rot[i]
	}
	celtFFT(output[:m], input[:m], 1)
	scale := 1 / float64(m)
	for i := 0; i < m; i++ {
		z := output[i] * rot[i]
		freq[2*i*stride] = float32(-real(z) * scale)
		freq[(n-1-2*i)*stride] = float32(imag(z) * scale)
	}
}

// celtAnalysisState retains the pre-emphasized overlap and previous input
// sample for each channel. Lower input rates are upsampled by zero insertion.
type celtAnalysisState struct {
	overlap  [2][celtOverlap]float32
	memory   [2]float32
	pitch    celtPrefilterState
	upsample int // zero value means 48 kHz (no upsampling)
}

func (s *celtAnalysisState) transform(f celtFrame, transient bool, pcm []int16, freq *[2][960]float32, allowPitch bool) celtPitchFilter {
	n, lm, blocks := f.samples(), f.lm, 1
	if transient {
		lm, blocks = 0, 1<<f.lm
	}
	block := n / blocks
	upsample := max(1, s.upsample)
	var input [2][960]float32
	for c := 0; c < f.channels; c++ {
		// Zero insertion and spectral gain compensation are linear. Apply
		// the gain before MDCT, keeping it out of the int16 domain.
		samples := input[c][:n]
		for i := 0; i < n/upsample; i++ {
			samples[i*upsample] = float32(pcm[i*f.channels+c]) * float32(upsample)
		}

		m := s.memory[c]
		for i, x := range samples {
			samples[i] = x - .85*m
			m = x
		}
		s.memory[c] = m
	}
	pitch := s.pitch.filter(&input, n, f.channels, upsample, allowPitch)
	var work [960 + celtOverlap]float32
	for c := 0; c < f.channels; c++ {
		copy(work[:celtOverlap], s.overlap[c][:])
		copy(work[celtOverlap:], input[c][:n])
		copy(s.overlap[c][:], work[n:n+celtOverlap])
		for b := 0; b < blocks; b++ {
			celtMDCT(freq[c][b:n], work[b*block:], lm, blocks)
		}
	}
	return pitch
}

// celtNormalize splits the spectrum into unit vectors and Q10 log2
// amplitudes relative to the CELT band means, as used by the energy coder.
func celtNormalize(f celtFrame, freq []float32, dst []float32, energy *[celtBandCount]int32) {
	clear(dst)
	clear(energy[:])
	for i := f.start; i < f.end; i++ {
		lo, hi := celtBands[i]<<f.lm, celtBands[i+1]<<f.lm
		var sum float64
		for _, v := range freq[lo:hi] {
			sum += float64(v) * float64(v)
		}
		if sum == 0 {
			energy[i] = -28 << 10
			continue
		}

		amp := math.Sqrt(sum)
		energy[i] = max(-28<<10, int32(math.Round(1024*math.Log2(amp)))-celtMeanEnergy[i]*64)
		for j := lo; j < hi; j++ {
			dst[j] = float32(float64(freq[j]) / amp)
		}
	}
}

func (s *celtAnalysisState) analyze(f celtFrame, transient bool, pcm []int16, spectrum *celtSpectrum, energy *celtEnergy, allowPitch bool) celtPitchFilter {
	var freq [2][960]float32
	pitch := s.transform(f, transient, pcm, &freq, allowPitch)
	*spectrum, *energy = celtSpectrum{}, celtEnergy{}
	for c := 0; c < f.channels; c++ {
		celtNormalize(f, freq[c][:f.samples()], spectrum.coefficients[c][:], &energy[c])
	}
	return pitch
}
