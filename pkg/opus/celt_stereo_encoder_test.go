package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestCELTStereoThetaEncoding(t *testing.T) {
	for _, n := range []int{2, 4} {
		for index := 0; index <= 256; index++ {
			angle := math.Pi * float64(index) / 512
			x := []float32{float32(math.Cos(angle)), -float32(math.Sin(angle)), 0, 0}
			y := []float32{x[0], -x[1], 0, 0}
			var data [16]byte
			e := newRangeEncoder(data[:])
			p := celtBandCoder{e: &e, remaining: 1000}
			s, inv := p.encodeStereoTheta(x[:n], y[:n], 1000, 0, false)
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(data[:])
			dec := celtBandCoder{d: &d, remaining: 1000}
			got, invert := dec.decodeStereoTheta(n, 1000, 0, false)
			if inv || invert || s.angle != index*64 || got != s || e.rng != d.rng || e.tellFrac() != d.tellFrac() || d.failed {
				t.Fatalf("n=%d index=%d: encoded %+v decoded %+v", n, index, s, got)
			}
		}
	}
}

func TestCELTIntensityStereoEncoding(t *testing.T) {
	for _, budget := range []int{16, 17, 200} {
		for _, remaining := range []int{16, 17, 200} {
			for _, sign := range []float32{-1, 1} {
				x, y := []float32{1, 0, 0, 0}, []float32{sign, 0, 0, 0}
				var data [16]byte
				e := newRangeEncoder(data[:])
				p := celtBandCoder{e: &e, remaining: remaining}
				s, inv := p.encodeStereoTheta(x, y, budget, 0, true)
				if err := e.finish(); err != nil {
					t.Fatal(err)
				}
				d := newRangeDecoder(data[:])
				dec := celtBandCoder{d: &d, remaining: remaining}
				got, invert := dec.decodeStereoTheta(4, budget, 0, true)
				want := sign < 0 && budget > 16 && remaining > 16
				if inv != want || invert != want || s != got || s.angle != 0 || e.rng != d.rng || e.tellFrac() != d.tellFrac() || d.failed {
					t.Fatalf("budget=%d remaining=%d sign=%g: inversion=%v/%v", budget, remaining, sign, inv, invert)
				}
				if want && (x[0] != 1 || y[0] != 0) {
					t.Fatalf("phase alignment: %v %v", x, y)
				}
			}
		}
	}
}

func testCELTStereoBandEncoding(t *testing.T, x, y, low []float32, band, lm, blocks, tf, budget, remaining, spread int, fill, seed uint32, intensity bool) {
	t.Helper()
	var data [256]byte
	var dx, dy, folded, dfolded [celtMaxBandSize]float32
	n := len(x)
	e := newRangeEncoder(data[:])
	enc := celtBandCoder{e: &e, band: band, remaining: remaining, spread: spread, seed: seed}
	mask := enc.codeStereoBand(x, y, low, folded[:n], budget, lm, blocks, tf, fill, intensity)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(data[:])
	dec := celtBandCoder{d: &d, band: band, remaining: remaining, spread: spread, seed: seed}
	gotMask := dec.codeStereoBand(dx[:n], dy[:n], low, dfolded[:n], budget, lm, blocks, tf, fill, intensity)
	if d.failed || e.rng != d.rng || e.tellFrac() != d.tellFrac() || enc.remaining != dec.remaining || enc.seed != dec.seed || mask != gotMask {
		t.Fatalf("band=%d lm=%d tf=%d budget=%d remaining=%d intensity=%v: coder state differs", band, lm, tf, budget, remaining, intensity)
	}
	for i := range x {
		if x[i] != dx[i] || y[i] != dy[i] || folded[i] != dfolded[i] {
			t.Fatalf("band=%d lm=%d tf=%d budget=%d intensity=%v: spectrum differs at %d", band, lm, tf, budget, intensity, i)
		}
	}
	for _, v := range [][]float32{x, y} {
		energy := celtTestEnergy(v)
		if math.IsNaN(energy) || energy > 1.001 {
			t.Fatalf("invalid energy: %g", energy)
		}
	}
}

func TestCELTStereoBandEncoding(t *testing.T) {
	r := rand.New(rand.NewSource(47))
	for lm := 0; lm <= 3; lm++ {
		for base := 0; base <= 4; base += 4 {
			blocks := 1
			if base == 4 {
				blocks <<= lm
			}
			for _, tf := range celtTFSelect[lm][base : base+4] {
				for band := 0; band < celtBandCount; band++ {
					n := (celtBands[band+1] - celtBands[band]) << lm
					for _, budget := range []int{0, 8, 40, 128, 280, 700} {
						for _, intensity := range []bool{false, true} {
							var x, y, low [celtMaxBandSize]float32
							for i := range x[:n] {
								x[i], y[i], low[i] = float32(r.NormFloat64()), float32(r.NormFloat64()), float32(r.NormFloat64())
							}
							celtNormalizeBand(x[:n], 1)
							celtNormalizeBand(y[:n], 1)
							original := low
							var folding []float32
							if r.Intn(2) == 0 {
								folding = low[:n]
							}
							testCELTStereoBandEncoding(t, x[:n], y[:n], folding, band, lm, blocks, tf, budget, budget+r.Intn(64), r.Intn(4), uint32(r.Intn(1<<blocks)), r.Uint32(), intensity)
							if low != original {
								t.Fatal("folding input was modified")
							}
						}
					}
				}
			}
		}
	}
}

func TestCELTStereoBandEncodingOrthogonal(t *testing.T) {
	// With orthogonal mid and side, either primary direction can be coded
	// exactly using one PVQ pulse and the raw sign bit for the other vector.
	for _, angle := range []float64{math.Pi / 8, 3 * math.Pi / 8} {
		for _, sign := range []float32{-1, 1} {
			m, s := float32(math.Cos(angle)), sign*float32(math.Sin(angle))
			x, y := []float32{m, -s}, []float32{m, s}
			testCELTStereoBandEncoding(t, x, y, nil, 8, 0, 1, 0, 400, 400, celtSpreadNone, 1, 0, false)
			if x[0] < 0 || y[0] < 0 || x[1]*sign >= 0 || y[1]*sign <= 0 || math.Abs(float64(x[0]-m)) > .01 || math.Abs(float64(y[1]-s)) > .01 {
				t.Fatalf("angle=%g sign=%g: %v %v", angle, sign, x, y)
			}
		}
	}
}

func FuzzCELTStereoBandEncoding(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4}, uint8(20), uint8(3), uint8(7), uint16(700), uint32(123))
	f.Add([]byte{0}, uint8(0), uint8(0), uint8(0), uint16(0), uint32(0))
	f.Fuzz(func(t *testing.T, src []byte, band, lm, flags uint8, budget uint16, seed uint32) {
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
		var x, y, low [celtMaxBandSize]float32
		for j := range x[:n] {
			x[j] = float32(int8(src[j%len(src)]))
			y[j] = float32(int8(src[(j+1)%len(src)]))
			low[j] = float32(int8(src[(j+2)%len(src)]))
		}
		celtNormalizeBand(x[:n], 1)
		celtNormalizeBand(y[:n], 1)
		var folding []float32
		if flags&32 != 0 {
			folding = low[:n]
		}
		b := int(budget) % 1000
		testCELTStereoBandEncoding(t, x[:n], y[:n], folding, i, l, blocks, tf, b, b+int(seed%32), int(flags>>3&3), seed&((1<<blocks)-1), seed, flags&64 != 0)
	})
}
