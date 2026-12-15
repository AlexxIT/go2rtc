package opus

import "math"

// See celt_energy_tables.go for the libopus copyright and license notice.

const celtOverlap = 120

// CELT's mean log2 band amplitudes, in Q4.
var celtMeanEnergy = [...]int32{103, 100, 92, 85, 81, 77, 72, 70, 78, 75, 73, 71, 78, 74, 69, 72, 70, 74, 76, 71, 60}

var celtWindow = func() (w [celtOverlap]float32) {
	for i := range w {
		s := math.Sin(math.Pi * (float64(i) + .5) / (2 * celtOverlap))
		w[i] = float32(math.Sin(math.Pi / 2 * s * s))
	}
	return
}()

// All four MDCT sizes use FFTs whose lengths divide 480.
var celtFFTRoots = func() (roots [480]complex128) {
	for i := range roots {
		s, c := math.Sincos(-2 * math.Pi * float64(i) / float64(len(roots)))
		roots[i] = complex(c, s)
	}
	return
}()

var celtMDCTRotations = func() (rot [4][480]complex128) {
	for lm := range rot {
		n := 120 << lm
		for i := 0; i < n/2; i++ {
			s, c := math.Sincos(math.Pi * (float64(i) + .125) / float64(n))
			rot[lm][i] = complex(c, -s)
		}
	}
	return
}()

// Twiddles for the terminal radix-5 butterfly. Keep the same roots and
// accumulation order as the larger FFTs.
var celtFFT5Roots = func() (roots [5][4]complex128) {
	for i := range roots {
		for j := range roots[i] {
			roots[i][j] = celtFFTRoots[(i*(j+1)%5)*96]
		}
	}
	return
}()

// celtFFT is an unscaled forward FFT for the CELT lengths (2^k * 3 * 5).
// Decimate the input into independent transforms, then combine in place.
func celtFFT(dst, src []complex128, stride int) {
	n := len(dst)
	if n == 5 {
		a, b, c, d, e := src[0], src[stride], src[2*stride], src[3*stride], src[4*stride]
		for i, r := range celtFFT5Roots {
			dst[i] = a + b*r[0] + c*r[1] + d*r[2] + e*r[3]
		}
		return
	}

	if n%2 == 0 {
		m := n / 2
		celtFFT(dst[:m], src, stride*2)
		celtFFT(dst[m:], src[stride:], stride*2)

		step := len(celtFFTRoots) / n
		for k := 0; k < m; k++ {
			a, b := dst[k], dst[m+k]*celtFFTRoots[k*step]
			dst[k], dst[m+k] = a+b, a-b
		}
		return
	}

	// The only remaining size is 15: three radix-5 transforms.
	celtFFT(dst[:5], src, stride*3)
	celtFFT(dst[5:10], src[stride:], stride*3)
	celtFFT(dst[10:], src[2*stride:], stride*3)
	for k := 0; k < 5; k++ {
		a, b, c := dst[k], dst[5+k], dst[10+k]
		for i := k; i < 15; i += 5 {
			dst[i] = a + b*celtFFTRoots[i*32] + c*celtFFTRoots[(i*64)%480]
		}
	}
}

// celtIMDCT computes the unwindowed, folded inverse MDCT (a reversed,
// negated DCT-IV). CELT uses an unscaled inverse and a scaled forward MDCT.
// Stride selects one short block from a frequency-interleaved spectrum.
func celtIMDCT(dst, freq []float32, lm, stride int) {
	n := len(dst)
	m := n / 2
	var input, output [480]complex128
	rot := &celtMDCTRotations[lm]
	// Pack the even and reversed odd bins into a half-length complex FFT.
	for i := 0; i < m; i++ {
		input[i] = complex(float64(freq[2*i*stride]), float64(freq[(n-1-2*i)*stride])) * rot[i]
	}
	celtFFT(output[:m], input[:m], 1)
	for i := 0; i < m; i++ {
		z := output[i] * rot[i]
		dst[2*i], dst[n-1-2*i] = float32(imag(z)), -float32(real(z))
	}
}

// The low-overlap MDCT needs only 60 saved samples between blocks. Its
// 120-sample window is applied across the boundary, not the entire frame.
type celtMDCTState struct {
	tail [2][celtOverlap / 2]float32
}

func celtOverlapAdd(dst, folded []float32, tail *[celtOverlap / 2]float32) {
	const half = celtOverlap / 2
	for i := 0; i < half; i++ {
		a, b := tail[i], folded[half-1-i]
		w0, w1 := celtWindow[i], celtWindow[celtOverlap-1-i]
		dst[i] = w1*a - w0*b
		dst[celtOverlap-1-i] = w0*a + w1*b
	}
	copy(dst[celtOverlap:], folded[half:len(folded)-half])
	copy(tail[:], folded[len(folded)-half:])
}

// celtDenormalize restores MDCT amplitudes in PCM sample units. Uncoded
// bands are zero, including the SILK portion of a hybrid frame.
func celtDenormalize(dst []float32, f celtFrame, spectrum []float32, energy *[celtBandCount]int32) {
	clear(dst)
	for i := f.start; i < f.end; i++ {
		gain := float32(math.Exp2(float64(min(32<<10, energy[i]+celtMeanEnergy[i]*64)) / 1024))
		for j := celtBands[i] << f.lm; j < celtBands[i+1]<<f.lm; j++ {
			dst[j] = spectrum[j] * gain
		}
	}
}

// synthesize writes planar PCM in sample units, before pitch postfilter
// and de-emphasis. It also advances the overlap state for silent frames.
func (s *celtMDCTState) synthesize(f celtFrame, h celtHeader, spectrum *celtSpectrum, energy *celtEnergy, pcm *[2][960]float32) {
	n, lm, blocks := f.samples(), f.lm, 1
	if h.transient {
		lm, blocks = 0, 1<<f.lm
	}
	block := n / blocks
	var freq, folded [960]float32
	for c := 0; c < f.channels; c++ {
		if h.silence {
			clear(freq[:n])
		} else {
			celtDenormalize(freq[:n], f, spectrum.coefficients[c][:n], &energy[c])
		}
		for b := 0; b < blocks; b++ {
			celtIMDCT(folded[:block], freq[b:n], lm, blocks)
			celtOverlapAdd(pcm[c][b*block:(b+1)*block], folded[:block], &s.tail[c])
		}
	}
}
