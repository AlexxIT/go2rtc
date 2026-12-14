package opus

import (
	"math"
	"math/rand"
	"testing"
)

// lpcFromFrequencies builds A directly from the complex-conjugate root
// pairs and the two fixed roots, independently of the search recurrence.
func lpcFromFrequencies(lsf [16]int32) (lpc [16]float64) {
	var p, q [18]float64
	p[0], p[1], q[0], q[1] = 1, 1, 1, -1
	for i := 0; i < 8; i++ {
		for parity, poly := range []*[18]float64{&p, &q} {
			c := -2 * math.Cos(float64(lsf[2*i+parity])*(math.Pi/32768))
			for j := 2*i + 3; j >= 2; j-- {
				poly[j] += c*poly[j-1] + poly[j-2]
			}
			poly[1] += c * poly[0]
		}
	}
	for i := range lpc {
		lpc[i] = -(p[i+1] + q[i+1]) / 2
	}
	return
}

func TestSILKLPCToLSF(t *testing.T) {
	for _, want := range [][16]int32{
		{896, 2944, 4864, 6912, 8832, 10880, 12800, 14848, 16768, 18816, 20736, 22784, 24704, 26624, 28544, 30592},
		{500, 1400, 3300, 3400, 6000, 8000, 10500, 12500, 14500, 16600, 18800, 21000, 23400, 25600, 28300, 31700},
		{100, 103, 2500, 5000, 7000, 9000, 11000, 13000, 15000, 17000, 19000, 21000, 23000, 25000, 28000, 32421},
	} {
		lpc := lpcFromFrequencies(want)
		got := silkLPCToLSF(lpc)
		for i, v := range got {
			if v < want[i]-1 || v > want[i]+1 {
				t.Fatalf("root %d: got %d want %d (all: %v)", i, v, want[i], got)
			}
		}
	}

	flat := silkLPCToLSF([16]float64{})
	for i, v := range flat {
		want := int32(math.Round(float64((i+1)*32768) / 17))
		if v != want {
			t.Fatalf("flat root %d: got %d want %d", i, v, want)
		}
	}
}

func TestSILKLPCToLSFExpansion(t *testing.T) {
	// Three roots in one grid interval: the initial search must fail,
	// but bandwidth expansion can recover a valid spectral envelope.
	lsf := [16]int32{500, 1400, 3340, 3350, 3360, 8000, 10500, 12500, 14500, 16600, 18800, 21000, 23400, 25600, 28300, 31700}
	lpc := lpcFromFrequencies(lsf)
	if _, ok := silkLPCFrequencies(lpc); ok {
		t.Fatal("expected initial search to miss two roots")
	}
	got := silkLPCToLSF(lpc)
	checkSILKEncoderLSF(t, got)
	if got == silkLPCToLSF([16]float64{}) {
		t.Fatal("bandwidth expansion unexpectedly lost spectral envelope")
	}
}

func TestSILKLPCToLSFFallback(t *testing.T) {
	// An unstable input that cannot be repaired by the bounded expansion.
	lpc := [16]float64{10}
	got := silkLPCToLSF(lpc)
	if want := silkLPCToLSF([16]float64{}); got != want {
		t.Fatalf("fallback: got %v want %v", got, want)
	}
	checkSILKEncoderLSF(t, got)
}

func TestSILKLPCToLSFAnalysis(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for k := 0; k < 500; k++ {
		var pcm [320]int16
		for i := range pcm {
			switch k % 5 {
			case 0:
				pcm[i] = int16(rng.Intn(65536) - 32768)
			case 1:
				pcm[i] = int16(30000 * math.Sin(float64(i*(k+1))*math.Pi/500))
			case 2:
				pcm[i] = int16(22000 * math.Sin(float64(i)/8) * math.Sin(float64(i*k)/500))
			case 3:
				pcm[i] = 32767
			case 4:
				pcm[i] = int16(30000*math.Sin(float64(i*k)*math.Pi/500) + float64(rng.Intn(1000)-500))
			}
		}
		lpc := analyzeSILKLPC(&pcm)
		lsf := silkLPCToLSF(lpc)
		checkSILKEncoderLSF(t, lsf)
		// Verify the unquantized conversion independently by rebuilding A.
		// A root error below one Q15 unit is sufficient for the encoder.
		roots, ok := silkLPCFrequencies(lpc)
		if !ok {
			t.Fatalf("analysis frame %d: root search failed", k)
		}
		var rounded [16]int32
		for i, v := range roots {
			rounded[i] = int32(math.Round(v))
		}
		rebuilt := lpcFromFrequencies(rounded)
		for i, v := range rebuilt {
			if math.Abs(v-lpc[i]) > 0.005 {
				t.Fatalf("frame %d coefficient %d: got %.6f want %.6f", k, i, v, lpc[i])
			}
		}
	}
}

func checkSILKEncoderLSF(t *testing.T, lsf [16]int32) {
	t.Helper()
	prev := int32(0)
	for i, v := range lsf {
		if v-prev < silkLSFDeltaWB[i] {
			t.Fatalf("invalid spacing: %v", lsf)
		}
		prev = v
	}
	if 32768-prev < silkLSFDeltaWB[16] {
		t.Fatalf("invalid upper bound: %v", lsf)
	}
	lpc := silkLSFToLPC(lsf[:])
	if !silkLPCStable(lpc[:]) {
		t.Fatalf("unstable decoded filter: %v", lpc)
	}
}

func FuzzSILKLPCToLSF(f *testing.F) {
	f.Add([]byte{0, 0, 255, 127, 0, 128})
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	f.Fuzz(func(t *testing.T, data []byte) {
		var pcm [320]int16
		for i := 0; i < len(pcm) && 2*i+1 < len(data); i++ {
			pcm[i] = int16(uint16(data[2*i]) | uint16(data[2*i+1])<<8)
		}
		checkSILKEncoderLSF(t, silkLPCToLSF(analyzeSILKLPC(&pcm)))
	})
}

func BenchmarkSILKLPCToLSF(b *testing.B) {
	var pcm [320]int16
	for i := range pcm {
		pcm[i] = int16(20000 * math.Sin(float64(i)/7))
	}
	lpc := analyzeSILKLPC(&pcm)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = silkLPCToLSF(lpc)
	}
}
