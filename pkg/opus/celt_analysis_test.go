package opus

import (
	"math"
	"math/rand"
	"testing"
)

// Direct MDCT with the CELT low-overlap window, without FFT or folding.
func referenceCELTMDCT(dst, pcm []float32) {
	n := len(dst)
	for k := range dst {
		var sum float64
		for i, x := range pcm {
			w := 1.0
			if i < celtOverlap {
				w = float64(celtWindow[i])
			} else if i >= n {
				w = float64(celtWindow[n+celtOverlap-1-i])
			}
			angle := math.Pi / float64(n) * (float64(n-celtOverlap/2+i) + .5) * (float64(k) + .5)
			sum += float64(x) * w * math.Cos(angle)
		}
		dst[k] = float32(2 * sum / float64(n))
	}
}

func TestCELTMDCT(t *testing.T) {
	rng := rand.New(rand.NewSource(41))
	for lm := 0; lm < 4; lm++ {
		n := 120 << lm
		pcm := make([]float32, n+celtOverlap)
		for i := range pcm {
			pcm[i] = 2*rng.Float32() - 1
		}
		want := make([]float32, n)
		referenceCELTMDCT(want, pcm)
		for _, stride := range []int{1, 2, 4, 8} {
			got := make([]float32, n*stride)
			for i := range got {
				got[i] = 9
			}
			celtMDCT(got, pcm, lm, stride)
			for i, v := range got {
				expected := float32(9)
				if i%stride == 0 {
					expected = want[i/stride]
				}
				if math.Abs(float64(v-expected)) > 3e-7 {
					t.Fatalf("lm %d stride %d bin %d: %g != %g", lm, stride, i, v, expected)
				}
			}
		}
	}
}

func TestCELTAnalysisRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for channels := 1; channels <= 2; channels++ {
		var analysis celtAnalysisState
		var synthesis celtMDCTState
		var filter celtPostfilterState
		history := make([]int16, celtOverlap*channels)
		for i, lm := range []int{3, 0, 1, 3, 2, 1, 0, 3, 2, 3} {
			f := celtFrame{lm: lm, channels: channels, end: celtBandCount}
			transient := i%2 != 0
			n := f.samples()
			pcm, got := make([]int16, n*channels), make([]int16, n*channels)
			for j := range pcm {
				pcm[j] = int16(rng.Intn(60001) - 30000)
			}
			want := append(history, pcm...)
			var freq, out [2][960]float32
			analysis.transform(f, transient, pcm, &freq, false)
			blocks, shift := 1, lm
			if transient {
				blocks, shift = 1<<lm, 0
			}
			block := n / blocks
			for c := 0; c < channels; c++ {
				var folded [960]float32
				for b := 0; b < blocks; b++ {
					celtIMDCT(folded[:block], freq[c][b:n], shift, blocks)
					celtOverlapAdd(out[c][b*block:(b+1)*block], folded[:block], &synthesis.tail[c])
				}
			}
			filter.process(f, celtHeader{}, &out, got)
			for j, v := range got {
				if math.Abs(float64(v)-float64(want[j])) > 1 {
					t.Fatalf("channels %d frame %d sample %d: %d != %d", channels, i, j, v, want[j])
				}
			}
			copy(history, want[len(got):])
		}
	}
}

func TestCELTAnalysisEnergy(t *testing.T) {
	for lm := 0; lm < 4; lm++ {
		for _, transient := range []bool{false, true} {
			f := celtFrame{lm: lm, start: 0, end: 19, channels: 2}
			pcm := make([]int16, f.samples()*f.channels)
			for i := 0; i < f.samples(); i++ {
				pcm[2*i] = int16(10000 * math.Sin(.13*float64(i)))
			}
			var analysis celtAnalysisState
			var spectrum celtSpectrum
			var energy celtEnergy
			analysis.analyze(f, transient, pcm, &spectrum, &energy, false)
			var reference celtAnalysisState
			var freq [2][960]float32
			reference.transform(f, transient, pcm, &freq, false)
			var restored [960]float32
			celtDenormalize(restored[:f.samples()], f, spectrum.coefficients[0][:], &energy[0])
			for b := f.start; b < f.end; b++ {
				lo, hi := celtBands[b]<<lm, celtBands[b+1]<<lm
				var sum float64
				for j := lo; j < hi; j++ {
					v := float64(spectrum.coefficients[0][j])
					sum += v * v
					if math.Abs(float64(restored[j]-freq[0][j])) > .00035*math.Abs(float64(freq[0][j]))+1e-6 {
						t.Fatalf("lm %d band %d: amplitude mismatch", lm, b)
					}
				}
				if sum != 0 && math.Abs(sum-1) > 2e-7 {
					t.Fatalf("lm %d band %d: non-unit norm %g", lm, b, sum)
				}
				if energy[1][b] != -28<<10 {
					t.Fatal("silent band has nonzero energy")
				}
			}
			for j := celtBands[f.end] << lm; j < len(restored); j++ {
				if spectrum.coefficients[0][j] != 0 {
					t.Fatal("out-of-band bin not cleared")
				}
			}
		}
	}
}

func BenchmarkCELTAnalysis(b *testing.B) {
	f := celtFrame{lm: 3, end: celtBandCount, channels: 2}
	var analysis celtAnalysisState
	var pcm [1920]int16
	var spectrum celtSpectrum
	var energy celtEnergy
	for i := range pcm {
		pcm[i] = int16(10000 * math.Sin(.13*float64(i)))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		analysis.analyze(f, false, pcm[:], &spectrum, &energy, false)
	}
}
