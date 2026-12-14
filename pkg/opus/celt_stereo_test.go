package opus

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestCELTStereoTheta(t *testing.T) {
	const qn = 256
	for _, n := range []int{2, 4} {
		for i := 0; i <= qn; i++ {
			var data [16]byte
			e := newRangeEncoder(data[:])
			if n == 2 {
				e.encodeUint(uint32(i), qn+1)
			} else {
				// Independently sum the stepped probability weights.
				var low, freq, total uint32
				for j := 0; j <= qn; j++ {
					w := uint32(1)
					if j <= qn/2 {
						w = 3
					}
					total += w
					if j < i {
						low += w
					} else if j == i {
						freq = w
					}
				}
				e.encode(low, low+freq, total)
			}
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}
			d := newRangeDecoder(data[:])
			p := celtPartitionDecoder{d: &d, remaining: 1000}
			s, invert := p.decodeStereoTheta(n, 1000, 0, false)
			if invert || s.angle != i*64 || d.rng != e.rng || s.cost != e.tellFrac()-8 {
				t.Fatalf("n=%d index=%d: %+v invert=%v", n, i, s, invert)
			}
		}
	}
}

func TestCELTIntensityStereo(t *testing.T) {
	for _, remaining := range []int{16, 17} {
		for _, budget := range []int{16, 17, 200} {
			for _, invert := range []bool{false, true} {
				var data [16]byte
				e := newRangeEncoder(data[:])
				e.encodeBit(invert, 2)
				if err := e.finish(); err != nil {
					t.Fatal(err)
				}
				d := newRangeDecoder(data[:])
				p := celtPartitionDecoder{d: &d, remaining: remaining}
				s, inv := p.decodeStereoTheta(4, budget, 0, true)
				read := remaining > 16 && budget > 16
				if inv != (read && invert) || s.angle != 0 || s.mid != 32767 || s.side != 0 || (s.cost > 0) != read {
					t.Fatalf("budget=%d remaining=%d invert=%v: %+v %v", budget, remaining, invert, s, inv)
				}
			}
		}
	}
}

func TestCELTStereoMerge(t *testing.T) {
	x := []float32{1, 0, 0}
	y := []float32{0, 0.6, 0}
	celtStereoMerge(x, y, 0.8)
	if math.Abs(float64(x[0]-0.8)) > 1e-6 || math.Abs(float64(x[1]+0.6)) > 1e-6 || math.Abs(float64(y[0]-0.8)) > 1e-6 || math.Abs(float64(y[1]-0.6)) > 1e-6 {
		t.Fatalf("orthogonal merge: %v %v", x, y)
	}
	x, y = []float32{1, 0, 0}, []float32{0.5, 0, 0}
	celtStereoMerge(x, y, 0.5)
	if x[0] != 1 || y[0] != 1 {
		t.Fatalf("degenerate merge: %v %v", x, y)
	}
}

func TestCELTStereoReference(t *testing.T) {
	// Independent Python reference with cumulative angle weights, direct
	// combinatorial CWRS counts, and double-precision spectral transforms.
	data, err := os.ReadFile("testdata/celt_stereo.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Data                               string
		Band, LM, Blocks, TF, Spread       int
		Budget, Remaining, Left, Tell, Raw int
		Seed, FinalSeed, Fill, RNG, Mask   uint32
		Low, Intensity                     bool
		X, Y, Folded                       []float32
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
		n := (celtBands[v.Band+1] - celtBands[v.Band]) << v.LM
		var x, y, folded, low [celtMaxBandSize]float32
		var lowband []float32
		if v.Low {
			for j := range low {
				low[j] = float32(j%7 - 3)
			}
			lowband = low[:n]
		}
		original := low
		mask := p.decodeStereoBand(x[:n], y[:n], lowband, folded[:n], v.Budget, v.LM, v.Blocks, v.TF, v.Fill, v.Intensity)
		if d.failed || mask != v.Mask || p.remaining != v.Left || d.rng != v.RNG || d.tellFrac() != v.Tell || d.rawOffset != v.Raw || p.seed != v.FinalSeed || low != original {
			t.Fatalf("vector %d: remaining=%d/%d mask=%x/%x range=%x/%x tell=%d/%d raw=%d/%d seed=%x/%x failed=%v", i, p.remaining, v.Left, mask, v.Mask, d.rng, v.RNG, d.tellFrac(), v.Tell, d.rawOffset, v.Raw, p.seed, v.FinalSeed, d.failed)
		}
		for k, got := range [][]float32{x[:n], y[:n], folded[:n]} {
			want := [][]float32{v.X, v.Y, v.Folded}[k]
			for j, z := range got {
				if math.Abs(float64(z-want[j])) > 5e-6 {
					t.Fatalf("vector %d output %d coefficient %d: %g != %g", i, k, j, z, want[j])
				}
			}
		}
	}
}

func FuzzCELTStereoBand(f *testing.F) {
	f.Add([]byte{0x64, 0x55, 0x12, 0x34, 0x99, 0x21, 0x55, 0x32}, uint8(20), uint8(7), uint8(3), uint16(900), false)
	f.Add([]byte{0xff, 0, 0, 0}, uint8(8), uint8(0), uint8(0), uint16(32), true)
	f.Fuzz(func(t *testing.T, data []byte, band, mode, spread uint8, budget uint16, intensity bool) {
		if len(data) > 1275 {
			return
		}
		i, lm := int(band)%celtBandCount, int(mode)%4
		n := (celtBands[i+1] - celtBands[i]) << lm
		blocks, tfIndex := 1, int(mode>>2)%8
		if tfIndex >= 4 {
			blocks <<= lm
		}
		d := newRangeDecoder(data)
		available := max(0, len(data)*64-d.tellFrac())
		p := celtPartitionDecoder{d: &d, band: i, remaining: available, spread: int(spread) % 4, seed: 1}
		var x, y [celtMaxBandSize]float32
		mask := p.decodeStereoBand(x[:n], y[:n], nil, nil, min(int(budget), available), lm, blocks, celtTFSelect[lm][tfIndex], (1<<blocks)-1, intensity)
		if mask >= 1<<blocks {
			t.Fatalf("collapse mask %x for %d blocks", mask, blocks)
		}
		for _, channel := range [][]float32{x[:n], y[:n]} {
			energy := celtTestEnergy(channel)
			if math.IsNaN(energy) || energy > 1.001 {
				t.Fatalf("invalid channel energy: %g", energy)
			}
		}
	})
}
