package opus

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"testing"
)

// The generic FFT used before specializing the radix-3 and radix-5
// butterflies. The fast path must preserve its arithmetic order.
func referenceCELTFFT(dst, src []complex128, stride int) {
	n := len(dst)
	if n == 1 {
		dst[0] = src[0]
		return
	}

	radix := 5
	if n%2 == 0 {
		radix = 2
	} else if n%3 == 0 {
		radix = 3
	}
	m := n / radix
	for j := 0; j < radix; j++ {
		referenceCELTFFT(dst[j*m:(j+1)*m], src[j*stride:], stride*radix)
	}

	step := len(celtFFTRoots) / n
	if radix == 2 {
		for k := 0; k < m; k++ {
			a, b := dst[k], dst[m+k]*celtFFTRoots[k*step]
			dst[k], dst[m+k] = a+b, a-b
		}
		return
	}

	for k := 0; k < m; k++ {
		var v [5]complex128
		for j := 0; j < radix; j++ {
			v[j] = dst[j*m+k]
		}
		for i := 0; i < radix; i++ {
			p := k + i*m
			sum := v[0]
			for j := 1; j < radix; j++ {
				sum += v[j] * celtFFTRoots[(p*j*step)%len(celtFFTRoots)]
			}
			dst[p] = sum
		}
	}
}

func TestCELTFFT(t *testing.T) {
	rng := rand.New(rand.NewSource(74))
	for _, n := range []int{5, 15, 60, 120, 240, 480} {
		for _, stride := range []int{1, 2, 4, 8} {
			src := make([]complex128, n*stride)
			got, want := make([]complex128, n), make([]complex128, n)
			for trial := 0; trial < 10; trial++ {
				for i := range src {
					src[i] = complex(rng.NormFloat64(), rng.NormFloat64())
				}
				celtFFT(got, src, stride)
				referenceCELTFFT(want, src, stride)
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("FFT %d stride %d bin %d: %v != %v", n, stride, i, got[i], want[i])
					}
				}
			}
		}
	}
}

// A direct DCT-IV is slow, but independent of the FFT implementation.
func referenceCELTIMDCT(dst, freq []float32, stride int) {
	n := len(dst)
	for i := range dst {
		var sum float64
		for k := 0; k < n; k++ {
			angle := math.Pi / float64(n) * (float64(n-i) - .5) * (float64(k) + .5)
			sum -= float64(freq[k*stride]) * math.Cos(angle)
		}
		dst[i] = float32(sum)
	}
}

func TestCELTIMDCT(t *testing.T) {
	rng := rand.New(rand.NewSource(34))
	for lm := 0; lm < 4; lm++ {
		n := 120 << lm
		for _, stride := range []int{1, 2, 4, 8} {
			freq := make([]float32, n*stride)
			for i := range freq {
				freq[i] = rng.Float32()*2 - 1
			}
			got, want := make([]float32, n), make([]float32, n)
			celtIMDCT(got, freq, lm, stride)
			referenceCELTIMDCT(want, freq, stride)
			for i := range got {
				if math.Abs(float64(got[i]-want[i])) > 2e-6 {
					t.Fatalf("lm %d stride %d sample %d: %g != %g", lm, stride, i, got[i], want[i])
				}
			}
		}
	}
}

func TestCELTOverlapAdd(t *testing.T) {
	for i := 0; i < celtOverlap; i++ {
		a, b := float64(celtWindow[i]), float64(celtWindow[celtOverlap-1-i])
		if math.Abs(a*a+b*b-1) > 1e-7 {
			t.Fatal("window does not satisfy the overlap condition")
		}
	}

	// Mix short and long blocks, then drain the overlap with silence.
	rng := rand.New(rand.NewSource(35))
	var tail, previous [60]float32
	for _, lm := range []int{0, 3, 0, 0, 2, 1, 0, 0} {
		n := 120 << lm
		freq, folded, direct, got := make([]float32, n), make([]float32, n), make([]float32, n), make([]float32, n)
		for i := range freq {
			freq[i] = rng.Float32()*2 - 1
		}
		celtIMDCT(folded, freq, lm, 1)
		referenceCELTIMDCT(direct, freq, 1)
		celtOverlapAdd(got, folded, &tail)
		for i := range got {
			var want float32
			switch {
			case i < 60:
				want = previous[i]*celtWindow[119-i] - direct[59-i]*celtWindow[i]
			case i < 120:
				want = previous[119-i]*celtWindow[119-i] + direct[i-60]*celtWindow[i]
			default:
				want = direct[i-60]
			}
			if math.Abs(float64(got[i]-want)) > 3e-6 {
				t.Fatalf("lm %d sample %d: %g != %g", lm, i, got[i], want)
			}
		}
		copy(previous[:], direct[n-60:])
	}
	var zero, got [120]float32
	celtOverlapAdd(got[:], zero[:], &tail)
	if got == zero || tail != ([60]float32{}) {
		t.Fatal("silence must drain the previous overlap")
	}
	celtOverlapAdd(got[:], zero[:], &tail)
	if got != zero {
		t.Fatal("second silent block must be zero")
	}
}

func TestCELTDenormalize(t *testing.T) {
	f := celtFrame{lm: 2, start: 17, end: 19, channels: 1}
	var freq, spectrum [960]float32
	var energy [celtBandCount]int32
	for i := range spectrum {
		spectrum[i], freq[i] = 1, -1
	}
	for i := range energy {
		energy[i] = -celtMeanEnergy[i]*64 + 1024
	}
	celtDenormalize(freq[:f.samples()], f, spectrum[:], &energy)
	for i, v := range freq[:f.samples()] {
		want := float32(0)
		if i >= celtBands[f.start]<<f.lm && i < celtBands[f.end]<<f.lm {
			want = 2
		}
		if v != want {
			t.Fatalf("bin %d: %g != %g", i, v, want)
		}
	}
}

// PCM references were decoded using libopus 1.5.2 (opus_decode_float),
// with a new 48 kHz decoder for each packet and no pitch postfilter.
// De-emphasis is inverted: x[n] = 32768*(y[n] - .85*y[n-1]).
// The result is stored in PCM sample units with eight fractional bits.
func TestCELTSynthesisPackets(t *testing.T) {
	data, err := os.ReadFile("testdata/celt_mdct.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Packet string
		PCM    []int32
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for i, v := range vectors {
		packet, err := hex.DecodeString(v.Packet)
		if err != nil {
			t.Fatal(err)
		}
		f, ok := celtFrameFromTOC(packet[0])
		if !ok || len(v.PCM) != f.samples()*f.channels {
			t.Fatal("invalid vector")
		}
		d := newRangeDecoder(packet[1:])
		h := decodeCELTHeader(&d, f)
		if h.gain != 0 || h.silence {
			t.Fatal("reference must contain an active frame without a postfilter")
		}
		var energy, prev1, prev2 celtEnergy
		for c := range prev1 {
			for j := range prev1[c] {
				prev1[c][j], prev2[c][j] = -28<<10, -28<<10
			}
		}
		var spectrum celtSpectrum
		decodeCELTSpectrum(&d, f, h, &energy, &prev1, &prev2, 0, &spectrum)
		var state celtMDCTState
		var pcm [2][960]float32
		state.synthesize(f, h, &spectrum, &energy, &pcm)
		var signal, noise float64
		for j, ref := range v.PCM {
			x := float64(ref) / 256
			diff := x - float64(pcm[j%f.channels][j/f.channels])
			signal += x * x
			noise += diff * diff
		}
		snr := 10 * math.Log10(signal/noise)
		if math.IsNaN(snr) || snr < 45 {
			t.Fatalf("packet %d: SNR %.2f dB", i, snr)
		}
		t.Logf("packet %d: lm=%d channels=%d transient=%t SNR %.2f dB", i, f.lm, f.channels, h.transient, snr)
	}
}

func BenchmarkCELTIMDCT(b *testing.B) {
	var freq, dst [960]float32
	freq[42] = 1
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		celtIMDCT(dst[:], freq[:], 3, 1)
	}
}

func FuzzCELTSynthesis(f *testing.F) {
	f.Add(byte(0xfc), []byte{1, 2, 3, 4, 5, 6, 7})
	f.Add(byte(0xf8), []byte{255, 254})
	f.Add(byte(0x74), []byte{12, 14, 33, 99, 50, 60, 200})
	f.Fuzz(func(t *testing.T, toc byte, data []byte) {
		frame, ok := celtFrameFromTOC(toc)
		if !ok || len(data) > 1275 {
			return
		}
		d := newRangeDecoder(data)
		h := decodeCELTHeader(&d, frame)
		var energy, prev1, prev2 celtEnergy
		var spectrum celtSpectrum
		decodeCELTSpectrum(&d, frame, h, &energy, &prev1, &prev2, 42, &spectrum)
		var state celtMDCTState
		var pcm [2][960]float32
		state.synthesize(frame, h, &spectrum, &energy, &pcm)
		for c := 0; c < frame.channels; c++ {
			for _, x := range pcm[c][:frame.samples()] {
				if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
					t.Fatal("non-finite sample")
				}
			}
		}
	})
}
