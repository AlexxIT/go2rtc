package opus

import (
	"math"
	"math/rand"
	"slices"
	"testing"
)

func TestCELTPVQSearch(t *testing.T) {
	for _, tt := range []struct {
		x    []float32
		k    int
		want []int
	}{
		{[]float32{0, 0, 0}, 4, []int{4, 0, 0}},
		{[]float32{0, -1, 0}, 128, []int{0, -128, 0}},
		{[]float32{1, -3, 2}, 6, []int{1, -3, 2}},
		{[]float32{1, -3, 2}, 0, []int{0, 0, 0}},
		{[]float32{1, -1, 1, -1}, 8, []int{2, -2, 2, -2}},
	} {
		got := make([]int, len(tt.x))
		searchCELTPulses(got, tt.x, tt.k)
		if !slices.Equal(got, tt.want) {
			t.Fatalf("x=%v k=%d: got %v want %v", tt.x, tt.k, got, tt.want)
		}
	}
}

func testCELTPVQSearchRoundTrip(t *testing.T, x []float32, k int) {
	t.Helper()
	var pulses, decoded [celtMaxBandSize]int
	y := pulses[:len(x)]
	searchCELTPulses(y, x, k)
	var sum int
	for i, v := range y {
		if float32(v)*x[i] < 0 {
			t.Fatalf("wrong sign at %d", i)
		}
		if v < 0 {
			v = -v
		}
		sum += v
	}
	if sum != k {
		t.Fatalf("L1=%d, want %d", sum, k)
	}

	var data [8]byte
	e := newRangeEncoder(data[:])
	if !encodeCELTPulses(&e, y, k) || e.finish() != nil {
		t.Fatal("encode failed")
	}
	d := newRangeDecoder(data[:])
	if !decodeCELTPulses(&d, decoded[:len(x)], k) || !slices.Equal(y, decoded[:len(x)]) {
		t.Fatal("pulse round-trip mismatch")
	}
	if e.rng != d.rng || e.tellFrac() != d.tellFrac() {
		t.Fatal("range mismatch")
	}
}

func TestCELTPVQSearchCodebooks(t *testing.T) {
	rng := rand.New(rand.NewSource(44))
	for n, costs := range celtPulseCosts {
		for q := 1; q <= len(costs); q++ {
			var x [celtMaxBandSize]float32
			for rep := 0; rep < 4; rep++ {
				for i := range x[:n] {
					x[i] = float32(rng.NormFloat64())
				}
				celtNormalizeBand(x[:n], 1)
				testCELTPVQSearchRoundTrip(t, x[:n], celtPulseCount(q))
			}
		}
	}
}

// Enumerate all unsigned pulse allocations independently of CWRS. The sign
// of the optimal allocation always agrees with the sign of the target.
func testCELTPVQOptimal(x []float32, k int, dot, norm float64) float64 {
	v := math.Abs(float64(x[0]))
	if len(x) == 1 {
		dot += v * float64(k)
		norm += float64(k * k)
		return dot * dot / norm
	}
	var best float64
	for p := 0; p <= k; p++ {
		best = max(best, testCELTPVQOptimal(x[1:], k-p, dot+v*float64(p), norm+float64(p*p)))
	}
	return best
}

func TestCELTPVQSearchQuality(t *testing.T) {
	rng := rand.New(rand.NewSource(44))
	worst := 1.0
	var total float64
	var count int
	for n := 2; n <= 6; n++ {
		for k := 1; k <= 8; k++ {
			for rep := 0; rep < 50; rep++ {
				x := make([]float32, n)
				for i := range x {
					x[i] = float32(rng.NormFloat64())
				}
				y := make([]int, n)
				searchCELTPulses(y, x, k)
				var dot, norm float64
				for i, v := range y {
					dot += float64(x[i]) * float64(v)
					norm += float64(v * v)
				}
				ratio := (dot * dot / norm) / testCELTPVQOptimal(x, k, 0, 0)
				worst = min(worst, ratio)
				total += ratio
				count++
			}
		}
	}
	t.Logf("squared cosine / optimum: min %.6f, mean %.6f (%d vectors)", worst, total/float64(count), count)
	if worst < 0.95 {
		t.Fatal("poor greedy pulse search")
	}
}

func TestCELTPVQEncodeInvalid(t *testing.T) {
	for _, tt := range []struct {
		y []int
		k int
	}{
		{nil, 0}, {[]int{0, 0}, -1}, {[]int{1, -2}, 2}, {[]int{1, -2}, 4},
		{[]int{math.MinInt}, 1}, {[]int{129}, 129}, {make([]int, 176), 128},
	} {
		var data [8]byte
		e := newRangeEncoder(data[:])
		if encodeCELTPulses(&e, tt.y, tt.k) || e.tell() != 1 || e.rng != 1<<31 || e.failed {
			t.Fatalf("invalid vector accepted: %v k=%d", tt.y, tt.k)
		}
	}
}

func FuzzCELTPVQEncode(f *testing.F) {
	f.Add([]byte{1, 255, 2}, uint8(8))
	f.Add([]byte{0}, uint8(40))
	f.Fuzz(func(t *testing.T, data []byte, q uint8) {
		n := min(len(data), celtMaxBandSize)
		if n == 0 || len(celtPulseCosts[n]) == 0 {
			return
		}
		var x [celtMaxBandSize]float32
		for i, v := range data[:n] {
			x[i] = float32(int8(v))
		}
		celtNormalizeBand(x[:n], 1)
		k := celtPulseCount(int(q) % (len(celtPulseCosts[n]) + 1))
		testCELTPVQSearchRoundTrip(t, x[:n], k)
	})
}

func BenchmarkCELTPVQEncode(b *testing.B) {
	for _, v := range []struct {
		name string
		n, k int
	}{{"n16k8", 16, 8}, {"n176k4", 176, 4}, {"n2k128", 2, 128}} {
		b.Run(v.name, func(b *testing.B) {
			var x [celtMaxBandSize]float32
			var y [celtMaxBandSize]int
			for i := range x[:v.n] {
				x[i] = float32(math.Sin(float64(i) + 0.2))
			}
			celtNormalizeBand(x[:v.n], 1)
			var data [8]byte
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				searchCELTPulses(y[:v.n], x[:v.n], v.k)
				e := newRangeEncoder(data[:])
				if !encodeCELTPulses(&e, y[:v.n], v.k) || e.finish() != nil {
					b.Fatal("encode failed")
				}
			}
		})
	}
}
