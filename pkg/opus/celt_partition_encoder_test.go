package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestCELTThetaEncoding(t *testing.T) {
	// Independently construct vectors whose energy ratios select every
	// symbol in the largest angle codebook, including both endpoints.
	for _, blocks := range []int{1, 2} {
		for i := 0; i <= 256; i++ {
			angle := math.Pi * float64(i) / 512
			mid := []float32{float32(math.Cos(angle)), 0}
			side := []float32{float32(math.Sin(angle)), 0}
			var data [16]byte
			e := newRangeEncoder(data[:])
			want := encodeCELTTheta(&e, mid, side, 400, 8, blocks)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(data[:])
			got := decodeCELTTheta(&d, 2, 400, 8, blocks)
			if want.angle != i*64 || got != want || e.rng != d.rng || e.tellFrac() != d.tellFrac() || d.failed {
				t.Fatalf("blocks=%d index=%d: encoded %+v decoded %+v", blocks, i, want, got)
			}
		}
	}
}

func TestCELTForwardSpreading(t *testing.T) {
	r := rand.New(rand.NewSource(45))
	for band := 0; band < celtBandCount; band++ {
		for lm := 0; lm <= 3; lm++ {
			n := (celtBands[band+1] - celtBands[band]) << lm
			for blocks := 1; blocks <= 1<<lm; blocks <<= 1 {
				for spread := celtSpreadNone; spread <= celtSpreadAggressive; spread++ {
					for _, k := range []int{1, 2, 4, 8, 16} {
						var x [celtMaxBandSize]float32
						for i := range x[:n] {
							x[i] = float32(r.NormFloat64())
						}
						celtNormalizeBand(x[:n], 1)
						want := x
						celtRotateSpectrum(x[:n], blocks, k, spread, true)
						if math.Abs(celtTestEnergy(x[:n])-1) > 2e-6 {
							t.Fatal("rotation changed energy")
						}
						celtSpreadVector(x[:n], blocks, k, spread)
						for i, v := range x[:n] {
							if math.Abs(float64(v-want[i])) > 2e-6 {
								t.Fatalf("rotation round trip: n=%d blocks=%d k=%d spread=%d i=%d", n, blocks, k, spread, i)
							}
						}
					}
				}
			}
		}
	}
}

func testCELTBandEncoding(t *testing.T, x, low []float32, band, lm, blocks, tf, budget, remaining, spread int, gain float32, fill, seed uint32) {
	t.Helper()
	var data [256]byte
	var a, b, dst [celtMaxBandSize]float32
	n := len(x)
	e := newRangeEncoder(data[:])
	enc := celtBandCoder{e: &e, band: band, remaining: remaining, spread: spread, seed: seed}
	mask := enc.codeBand(x, low, a[:n], budget, lm, blocks, tf, gain, fill)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}

	d := newRangeDecoder(data[:])
	dec := celtBandCoder{d: &d, band: band, remaining: remaining, spread: spread, seed: seed}
	gotMask := dec.codeBand(dst[:n], low, b[:n], budget, lm, blocks, tf, gain, fill)
	if d.failed || e.rng != d.rng || e.tellFrac() != d.tellFrac() || enc.remaining != dec.remaining || enc.seed != dec.seed || mask != gotMask {
		t.Fatalf("band=%d lm=%d blocks=%d tf=%d budget=%d remaining=%d: coder state differs", band, lm, blocks, tf, budget, remaining)
	}
	for i, v := range x {
		if v != dst[i] || a[i] != b[i] || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("band=%d lm=%d blocks=%d tf=%d budget=%d i=%d: spectrum=%g/%g folding=%g/%g", band, lm, blocks, tf, budget, i, v, dst[i], a[i], b[i])
		}
	}
}

func TestCELTBandEncoding(t *testing.T) {
	r := rand.New(rand.NewSource(46))
	for lm := 0; lm <= 3; lm++ {
		for base := 0; base <= 4; base += 4 {
			blocks := 1
			if base == 4 {
				blocks = 1 << lm
			}
			for _, tf := range celtTFSelect[lm][base : base+4] {
				for band := 0; band < celtBandCount; band++ {
					n := (celtBands[band+1] - celtBands[band]) << lm
					for _, budget := range []int{0, 8, 40, 128, 280, 700} {
						var x, low [celtMaxBandSize]float32
						for i := range x[:n] {
							x[i] = float32(r.NormFloat64())
							low[i] = float32(r.NormFloat64())
						}
						celtNormalizeBand(x[:n], 1)
						original := low
						fill := uint32(r.Intn(1 << blocks))
						spread := r.Intn(4)
						remaining := budget + r.Intn(64)
						if r.Intn(2) == 0 {
							testCELTBandEncoding(t, x[:n], nil, band, lm, blocks, tf, budget, remaining, spread, 1, fill, r.Uint32())
						} else {
							testCELTBandEncoding(t, x[:n], low[:n], band, lm, blocks, tf, budget, remaining, spread, 1, fill, r.Uint32())
						}
						if low != original {
							t.Fatal("folding input was modified")
						}
					}
				}
			}
		}
	}
}

func TestCELTBandEncodingPulse(t *testing.T) {
	// A single pulse and no spreading must reproduce a signed basis vector.
	for i := 0; i < 16; i++ {
		var x [16]float32
		x[i] = -1
		budget := celtPulseCost(16, 1)
		want := x
		testCELTBandEncoding(t, x[:], nil, 12, 2, 1, 0, budget, budget, celtSpreadNone, 1, 1, 0)
		if x != want {
			t.Fatalf("pulse %d: %v", i, x)
		}
	}
}

func FuzzCELTBandEncoding(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4}, uint8(20), uint8(3), uint8(7), uint16(700), uint16(800), uint32(123))
	f.Add([]byte{0}, uint8(0), uint8(0), uint8(0), uint16(0), uint16(0), uint32(0))
	f.Fuzz(func(t *testing.T, src []byte, band, lm, flags uint8, budget, remaining uint16, seed uint32) {
		if len(src) == 0 {
			return
		}
		i, l := int(band)%celtBandCount, int(lm)%4
		blocks, base := 1, 0
		if flags&1 != 0 {
			blocks, base = 1<<l, 4
		}
		tf := celtTFSelect[l][base+int(flags>>1&3)]
		n := (celtBands[i+1] - celtBands[i]) << l
		var x, low [celtMaxBandSize]float32
		for j := range x[:n] {
			x[j] = float32(int8(src[j%len(src)]))
			low[j] = float32(int8(src[(j+1)%len(src)]))
		}
		celtNormalizeBand(x[:n], 1)
		var folding []float32
		if flags&32 != 0 {
			folding = low[:n]
		}
		avail := int(remaining) % 1000
		testCELTBandEncoding(t, x[:n], folding, i, l, blocks, tf, min(int(budget)%1000, avail), avail, int(flags>>3&3), 0.75, seed&((1<<blocks)-1), seed)
	})
}
