package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestSILKQuantizeLSF(t *testing.T) {
	// Use every first-stage codeword, then check an off-grid spectrum.
	for stage1 := range silkLSFCodebookWB {
		want := reconstructSILKLSF(silkLSFIndices{stage1: stage1}, true)
		got := quantizeSILKLSF(want)
		decoded := reconstructSILKLSF(got, true)
		if decoded != want {
			t.Fatalf("stage1 %d: quantization changed codebook vector: %v", stage1, got)
		}
	}
	want := silkLPCToLSF([16]float64{})
	got := quantizeSILKLSF(want)
	checkSILKQuantizedLSF(t, got)
	if rms := silkLSFError(want, reconstructSILKLSF(got, true)); rms > 256 {
		t.Fatalf("flat filter RMS error: %.1f", rms)
	}
}

func TestSILKQuantizeLSFAnalysis(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var sumBefore, sumAfter float64
	for k := 0; k < 100; k++ {
		var pcm [320]int16
		for i := range pcm {
			switch k % 4 {
			case 0:
				pcm[i] = int16(rng.Intn(65536) - 32768)
			case 1:
				pcm[i] = int16(28000 * math.Sin(float64(i*(k+1))*math.Pi/500))
			case 2:
				pcm[i] = int16(20000 * math.Sin(float64(i)/8) * math.Sin(float64(i*k)/500))
			case 3:
				pcm[i] = int16(22000*math.Sin(float64(i*k)*math.Pi/500) + float64(rng.Intn(1000)-500))
			}
		}
		want := silkLPCToLSF(analyzeSILKLPC(&pcm))
		got := quantizeSILKLSF(want)
		checkSILKQuantizedLSF(t, got)
		decoded := reconstructSILKLSF(got, true)
		after := silkLSFError(want, decoded)
		before := math.Inf(1)
		for stage1 := range silkLSFCodebookWB {
			before = min(before, silkLSFError(want, reconstructSILKLSF(silkLSFIndices{stage1: stage1}, true)))
		}
		sumBefore += before
		sumAfter += after
	}
	t.Logf("mean frame RMS error (Q15): %.1f -> %.1f", sumBefore/100, sumAfter/100)
	if sumAfter >= sumBefore*0.5 {
		t.Fatal("residual quantization did not sufficiently improve the first stage")
	}
}

func checkSILKQuantizedLSF(t *testing.T, indices silkLSFIndices) {
	t.Helper()
	if indices.stage1 < 0 || indices.stage1 >= 32 || indices.interp != 4 {
		t.Fatalf("invalid indices: %v", indices)
	}
	for _, v := range indices.stage2 {
		if v < -10 || v > 10 {
			t.Fatalf("invalid residual: %d", v)
		}
	}
	checkSILKEncoderLSF(t, reconstructSILKLSF(indices, true))

	// Check that the actual frame writer and reader agree on the indices.
	var buf [256]byte
	e := newRangeEncoder(buf[:])
	if err := encodeSILKFrame(&e, [4]int{32, 4, 4, 4}, indices, 0, 0, &[320]int16{}); err != nil {
		t.Fatal(err)
	}
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf[:e.pos])
	h := decodeSILKHeader(&d, 1, 1)
	signal, offset := decodeSILKFrameType(&d, h.vad[0] != 0)
	decodeSILKGains(&d, signal, 4, false, 0)
	if got := decodeSILKLSF(&d, signal, true, 4); got != indices {
		t.Fatalf("LSF round-trip: got %v want %v", got, indices)
	}
	d.decodeICDF([]uint8{192, 128, 64, 0}, 8)
	var pulses [320]int16
	decodeSILKPulses(&d, pulses[:], signal, offset)
	if d.rng != e.rng || d.tell() != e.tell() {
		t.Fatal("range state mismatch")
	}
}

func silkLSFError(a, b [16]int32) float64 {
	var sum float64
	for i, v := range a {
		d := float64(v - b[i])
		sum += d * d
	}
	return math.Sqrt(sum / 16)
}

func FuzzSILKQuantizeLSF(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3})
	f.Add([]byte{255, 255})
	f.Fuzz(func(t *testing.T, b []byte) {
		var lsf [16]int32
		for i := range lsf {
			if len(b) != 0 {
				lsf[i] = (int32(b[(2*i)%len(b)])<<8 | int32(b[(2*i+1)%len(b)])) & 32767
			}
		}
		stabilizeSILKLSF(lsf[:], silkLSFDeltaWB[:])
		checkSILKQuantizedLSF(t, quantizeSILKLSF(lsf))
	})
}

func BenchmarkSILKQuantizeLSF(b *testing.B) {
	lsf := silkLPCToLSF([16]float64{})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		quantizeSILKLSF(lsf)
	}
}
