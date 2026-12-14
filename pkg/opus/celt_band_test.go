package opus

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func celtTestEnergy(x []float32) float64 {
	var sum float64
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return sum
}

func TestCELTFolding(t *testing.T) {
	var d = newRangeDecoder([]byte{0x42, 0x11})
	p := celtPartitionDecoder{d: &d, band: 12, seed: 1}
	before := d
	var dst [4]float32
	low := []float32{1, -2, 3, -4}
	if mask := p.fold(dst[:], low, 2, 0.5, 1); mask != 1 {
		t.Fatalf("fold mask = %x", mask)
	}
	// The first four values of the specified LCG starting at seed 1.
	want := make([]float32, len(low))
	// Derive the signs from the fixed reference states, not the decoder.
	states := [...]uint32{1015568748, 1586005467, 2165703038, 3027450565}
	for i, state := range states {
		want[i] = low[i] - 1.0/256
		if state&0x8000 != 0 {
			want[i] = low[i] + 1.0/256
		}
	}
	scale := 0.5 / math.Sqrt(celtTestEnergy(want))
	for i, v := range dst {
		if math.Abs(float64(v)-float64(want[i])*scale) > 1e-7 {
			t.Fatalf("folded coefficient %d: %g", i, v)
		}
	}
	if p.seed != states[3] || d.rng != before.rng || d.tellFrac() != before.tellFrac() {
		t.Fatal("folding changed the wrong state")
	}
	p.seed = 1
	if mask := p.fold(dst[:], nil, 2, 1, 1); mask != 3 {
		t.Fatalf("noise mask = %x", mask)
	}
	for i, state := range states {
		want[i] = float32(int32(state) >> 20)
	}
	scale = 1 / math.Sqrt(celtTestEnergy(want))
	for i, v := range dst {
		if math.Abs(float64(v)-float64(want[i])*scale) > 1e-7 {
			t.Fatalf("noise coefficient %d: %g", i, v)
		}
	}
	if mask := p.fold(dst[:], low, 2, 1, 4); mask != 0 || p.seed != states[3] || celtTestEnergy(dst[:]) != 0 {
		t.Fatal("empty fill must consume no noise")
	}
}

func TestCELTSpread(t *testing.T) {
	// Reference rotation of a single pulse: a four-dimensional block
	// with no secondary stride. The first pair is rotated twice.
	for spread, factor := range []int{15, 10, 5} {
		x := []float32{1, 0, 0, 0}
		theta := math.Pi / 4 * math.Pow(4/float64(4+factor), 2)
		s, c := math.Sincos(theta)
		// Forward pass yields c, sc, s²c, s³. Reverse pass starts at i=1.
		y1, y2 := s*c*c-s*s*s*c, s*s*c*c+s*s*c
		want := []float64{c*c - s*y1, s*c + c*y1, y2, s * s * s}
		celtSpreadVector(x, 1, 1, spread+1)
		for i, v := range x {
			if math.Abs(float64(v)-want[i]) > 2e-7 {
				t.Fatalf("spread %d coefficient %d: %g != %g", spread+1, i, v, want[i])
			}
		}
	}
	for _, n := range []int{8, 16, 24, 48, 176} {
		for _, blocks := range []int{1, 2, 4, 8} {
			for spread := celtSpreadNone; spread <= celtSpreadAggressive; spread++ {
				var x [celtMaxBandSize]float32
				x[0] = 1
				celtSpreadVector(x[:n], blocks, 1, spread)
				if math.Abs(celtTestEnergy(x[:n])-1) > 2e-6 || celtTestEnergy(x[n/blocks:]) != 0 {
					t.Fatalf("rotation changed energy or crossed blocks: n=%d blocks=%d spread=%d", n, blocks, spread)
				}
			}
		}
	}
}

func TestCELTTransforms(t *testing.T) {
	for _, blocks := range []int{1, 2, 4, 8, 16} {
		for _, long := range []bool{false, true} {
			var src, dst [48]float32
			for i := range src {
				src[i] = float32(i + 1)
			}
			dst = src
			celtInterleave(dst[:], 48/blocks, blocks, long, false)
			if blocks == 4 && long && dst[0] != 2 {
				t.Fatal("wrong Hadamard permutation")
			}
			celtInterleave(dst[:], 48/blocks, blocks, long, true)
			if dst != src {
				t.Fatal("interleave round trip")
			}
			dst = src
			celtHaar(dst[:], 48/blocks, blocks)
			celtHaar(dst[:], 48/blocks, blocks)
			for i, v := range dst {
				if math.Abs(float64(v-src[i])) > 1e-5 {
					t.Fatal("Haar round trip")
				}
			}
		}
	}
}

func TestCELTBand(t *testing.T) {
	// With no bits, all TF transforms must preserve the energy of the
	// folded spectrum, restore the original block order and keep lowband.
	for lm := 0; lm < 4; lm++ {
		for _, transient := range []bool{false, true} {
			blocks, base := 1, 0
			if transient {
				blocks, base = 1<<lm, 4
			}
			for _, tf := range celtTFSelect[lm][base : base+4] {
				for band := 0; band < celtBandCount; band++ {
					n := (celtBands[band+1] - celtBands[band]) << lm
					if n == 1 {
						continue
					}
					var dst, low, folded [celtMaxBandSize]float32
					for i := range low {
						low[i] = float32(i%5 - 2)
					}
					original := low
					d := newRangeDecoder([]byte{0x42, 0x12})
					p := celtPartitionDecoder{d: &d, band: band, seed: 1}
					mask := p.decodeBand(dst[:n], low[:n], folded[:n], 0, lm, blocks, tf, 1, (1<<blocks)-1)
					if mask != (1<<blocks)-1 || low != original || math.Abs(celtTestEnergy(dst[:n])-1) > 3e-6 || math.Abs(celtTestEnergy(folded[:n])-float64(n)) > 0.0005 {
						t.Fatalf("lm=%d blocks=%d tf=%d band=%d mask=%x energy=%g", lm, blocks, tf, band, mask, celtTestEnergy(dst[:n]))
					}
				}
			}
		}
	}
	// One-bin bands use a raw sign bit, not a CWRS symbol.
	d := newRangeDecoder([]byte{0, 1})
	p := celtPartitionDecoder{d: &d, remaining: 8}
	var dst, folded [1]float32
	if p.decodeBand(dst[:], nil, folded[:], 8, 0, 1, 0, 1, 1) != 1 || dst[0] != -1 || folded != dst || p.remaining != 0 {
		t.Fatal("single coefficient sign")
	}
}

func FuzzCELTBand(f *testing.F) {
	f.Add([]byte{0x64, 0x55, 0x12, 0x34, 0x99, 0x21, 0x55, 0x32}, uint8(20), uint8(3), uint8(7), uint16(900), uint32(1), true)
	f.Fuzz(func(t *testing.T, data []byte, band, mode, flags uint8, budget uint16, seed uint32, folded bool) {
		if len(data) > 1275 {
			return
		}
		i, lm := int(band)%celtBandCount, int(mode)%4
		n := (celtBands[i+1] - celtBands[i]) << lm
		blocks := 1
		if flags&4 != 0 {
			blocks <<= lm
		}
		tf := celtTFSelect[lm][flags&7]
		d := newRangeDecoder(data)
		available := max(0, len(data)*64-d.tellFrac())
		p := celtPartitionDecoder{d: &d, band: i, remaining: available, spread: int(flags>>3) & 3, seed: seed}
		var dst, low [celtMaxBandSize]float32
		var lowband []float32
		if folded {
			lowband = low[:n]
			for j := range lowband {
				lowband[j] = float32(j%7 - 3)
			}
		}
		mask := p.decodeBand(dst[:n], lowband, nil, min(int(budget), available), lm, blocks, tf, 1, seed&((1<<blocks)-1))
		if mask >= 1<<blocks || math.IsNaN(celtTestEnergy(dst[:n])) || celtTestEnergy(dst[:n]) > 1.002 {
			t.Fatalf("mask=%x energy=%g", mask, celtTestEnergy(dst[:n]))
		}
	})
}

func TestCELTBandReference(t *testing.T) {
	// Independent Python reference with direct CWRS counts and double precision transforms.
	data, err := os.ReadFile("testdata/celt_band.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Data                                                             string
		Band, LM, Blocks, TF, Spread, Budget, Remaining, Left, Tell, Raw int
		Seed, FinalSeed, Fill, RNG, Mask                                 uint32
		Low                                                              bool
		Spectrum                                                         []float32
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for i, v := range vectors {
		payload, err := hex.DecodeString(v.Data)
		if err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(payload)
		p := celtPartitionDecoder{d: &d, band: v.Band, remaining: v.Remaining, spread: v.Spread, seed: v.Seed}
		n := len(v.Spectrum)
		var dst, low [celtMaxBandSize]float32
		var lowband []float32
		if v.Low {
			lowband = low[:n]
			for j := range lowband {
				lowband[j] = float32(j%7 - 3)
			}
		}
		mask := p.decodeBand(dst[:n], lowband, nil, v.Budget, v.LM, v.Blocks, v.TF, 1, v.Fill)
		if d.failed || mask != v.Mask || p.remaining != v.Left || p.seed != v.FinalSeed || d.rng != v.RNG || d.tellFrac() != v.Tell || d.rawOffset != v.Raw {
			t.Fatalf("vector %d: mask=%x/%x left=%d/%d seed=%x/%x rng=%x/%x tell=%d/%d raw=%d/%d failed=%v", i, mask, v.Mask, p.remaining, v.Left, p.seed, v.FinalSeed, d.rng, v.RNG, d.tellFrac(), v.Tell, d.rawOffset, v.Raw, d.failed)
		}
		for j, x := range dst[:n] {
			if math.Abs(float64(x-v.Spectrum[j])) > 3e-6 {
				t.Fatalf("vector %d coefficient %d: %g != %g", i, j, x, v.Spectrum[j])
			}
		}
	}
}
