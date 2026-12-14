package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestAnalyzeSILKLPC(t *testing.T) {
	var silence, dc, tone, alternating, impulse, speech [320]int16
	for i := range dc {
		dc[i] = 32767
		alternating[i] = 32767
		if i%2 == 0 {
			alternating[i] = -32768
		}
		tone[i] = int16(20000 * math.Sin(2*math.Pi*440*float64(i)/16000))
		// A harmonic signal with a slowly changing amplitude.
		x := 2 * math.Pi * 180 * float64(i) / 16000
		speech[i] = int16((0.6 + 0.4*math.Sin(x/20)) * (9000*math.Sin(x) + 6000*math.Sin(3*x) + 4000*math.Sin(7*x)))
	}
	impulse[160] = -32768

	if got := analyzeSILKLPC(&silence); got != ([16]float64{}) {
		t.Fatalf("silence: %v", got)
	}
	if got := analyzeSILKLPC(&impulse); got != ([16]float64{}) {
		t.Fatalf("impulse: %v", got)
	}

	for _, tc := range []struct {
		name string
		src  *[320]int16
	}{
		{"dc", &dc},
		{"tone", &tone},
		{"alternating", &alternating},
		{"speech-like", &speech},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lpc := analyzeSILKLPC(tc.src)
			checkSILKAnalysisStable(t, lpc)

			// Evaluate prediction on the original PCM, not the tapered data.
			var inputEnergy, residualEnergy float64
			for i := len(lpc); i < len(tc.src); i++ {
				x := float64(tc.src[i])
				residual := x
				for j, a := range lpc {
					residual -= a * float64(tc.src[i-j-1])
				}
				inputEnergy += x * x
				residualEnergy += residual * residual
			}
			if residualEnergy > inputEnergy*0.05 {
				t.Fatalf("residual/input energy: %g", residualEnergy/inputEnergy)
			}
		})
	}
}

func TestAnalyzeSILKLPCAutoregressive(t *testing.T) {
	// Generate an AR(2) process with known prediction coefficients.
	// Average multiple independent frames to reduce estimation noise.
	rng := rand.New(rand.NewSource(1))
	var mean [16]float64
	const frames = 64
	for range frames {
		var src [320]int16
		var x1, x2 float64
		for i := -100; i < len(src); i++ {
			x := 0.75*x1 - 0.35*x2 + 1000*rng.NormFloat64()
			if i >= 0 {
				src[i] = int16(math.Round(x))
			}
			x1, x2 = x, x1
		}
		lpc := analyzeSILKLPC(&src)
		checkSILKAnalysisStable(t, lpc)
		for i, a := range lpc {
			mean[i] += a / frames
		}
	}
	for i, want := range [16]float64{0.75, -0.35} {
		if math.Abs(mean[i]-want) > 0.04 {
			t.Errorf("tap %d: got %g, want %g", i, mean[i], want)
		}
	}
}

// Check stability independently of the forward recursion using the
// reflection coefficients recovered by the inverse (step-down) recursion.
func checkSILKAnalysisStable(t *testing.T, lpc [16]float64) {
	t.Helper()
	for i := len(lpc) - 1; i >= 0; i-- {
		k := lpc[i]
		if math.IsNaN(k) || math.Abs(k) >= 1 {
			t.Fatalf("unstable reflection coefficient %d: %g", i, k)
		}
		previous := lpc
		for j := 0; j < i; j++ {
			lpc[j] = (previous[j] + k*previous[i-j-1]) / (1 - k*k)
		}
	}
}

func FuzzAnalyzeSILKLPC(f *testing.F) {
	f.Add([]byte{0, 0})
	f.Add([]byte{0, 128, 255, 127})
	f.Add([]byte{1, 0, 2, 0, 3, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 2 {
			return
		}
		var src [320]int16
		for i := range src {
			j := 2 * i % (len(data) &^ 1)
			src[i] = int16(uint16(data[j]) | uint16(data[j+1])<<8)
		}
		checkSILKAnalysisStable(t, analyzeSILKLPC(&src))
	})
}

func BenchmarkAnalyzeSILKLPC(b *testing.B) {
	var src [320]int16
	for i := range src {
		src[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = analyzeSILKLPC(&src)
	}
}
