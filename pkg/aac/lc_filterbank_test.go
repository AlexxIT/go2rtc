package aac

import (
	"math"
	"testing"
)

func TestLCIMDCT(t *testing.T) {
	for _, n := range []int{128, 1024} {
		tr := lcNewTransform(n)
		src := make([]float32, n)
		dst := make([]float32, 2*n)
		scratch := make([]complex64, n/2)
		for i := range src {
			src[i] = float32(math.Sin(float64(i)*.27) + math.Cos(float64(i)*.091))
		}
		tr.inverse(dst, src, scratch)
		for i, x := range dst {
			var want float64
			for k, v := range src {
				want += float64(v) * math.Cos(math.Pi/float64(n)*(float64(i)+.5+float64(n)/2)*(float64(k)+.5))
			}
			want /= float64(n)
			if math.Abs(float64(x)-want) > 2e-6 {
				t.Fatalf("N=%d i=%d: %g != %g", n, i, x, want)
			}
		}
	}
}

func TestLCPCM(t *testing.T) {
	// Check half-way values and their immediate float32 neighbors, including
	// clipping limits. The previous conversion used float64 math.Round.
	for i := -32770; i <= 32770; i++ {
		v := float32(i) + .5
		for _, x := range []float32{v, math.Nextafter32(v, float32(math.Inf(-1))), math.Nextafter32(v, float32(math.Inf(1)))} {
			want := int16(math.Round(float64(max(-32768, min(32767, x)))))
			if got := lcPCM(x); got != want {
				t.Fatalf("%g: %d != %d", x, got, want)
			}
		}
	}
	if lcPCM(float32(math.NaN())) != 0 || lcPCM(float32(math.Inf(1))) != 32767 || lcPCM(float32(math.Inf(-1))) != -32768 {
		t.Fatal("non-finite sample")
	}
}

func TestLCMDCT(t *testing.T) {
	for _, n := range []int{128, 1024} {
		tr := lcNewTransform(n)
		src, dst := make([]float32, 2*n), make([]float32, n)
		for i := range src {
			src[i] = float32(math.Sin(float64(i)*.27) + math.Cos(float64(i)*.091))
		}
		tr.forward(dst, src, make([]complex64, n/2))
		for k, v := range dst {
			var want float64
			for i, x := range src {
				want += 2 * float64(x) * math.Cos(math.Pi/float64(n)*(float64(i)+.5+float64(n)/2)*(float64(k)+.5))
			}
			if math.Abs(float64(v)-want) > 0.001 {
				t.Fatalf("N=%d k=%d: %g != %g", n, k, v, want)
			}
		}
	}
}

// Verify time-domain alias cancellation without quantization. Window changes
// are especially important because every frame overlaps its predecessor.
func TestLCAnalysisSynthesis(t *testing.T) {
	e, _ := NewEncoder(48000, 1, 64000)
	d, _ := NewDecoder(e.Config())
	src, prev := make([]int16, AUTime), make([]int16, AUTime)
	out := make([]int16, AUTime)
	for frame, seq := range []int{lcLong, lcStart, lcShort, lcShort, lcStop, lcLong} {
		for k := range src {
			src[k] = int16(12000 * math.Sin(float64(frame*AUTime+k)*.193))
		}
		e.seq = seq
		e.analyze(&e.ch[0], src, 1)
		d.ch[0].spec = e.ch[0].spec
		d.ch[0].info.seq = seq
		d.synth(&d.ch[0], out, 0)
		for k, v := range out {
			if absDiff := math.Abs(float64(int(v) - int(prev[k]))); absDiff > 1 {
				t.Fatalf("frame %d sample %d: %d != %d", frame, k, v, prev[k])
			}
		}
		copy(prev, src)
	}
}
