package opus

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestCELTTheta(t *testing.T) {
	// At this budget the angle resolution reaches its maximum (256).
	// Exercise every symbol, including both endpoints and the peak of the PDF.
	const qn = 256
	for _, blocks := range []int{1, 2} {
		for index := 0; index <= qn; index++ {
			var data [16]byte
			e := newRangeEncoder(data[:])
			if blocks > 1 {
				e.encodeUint(uint32(index), qn+1)
			} else {
				var low, total int
				for i := 0; i <= qn; i++ {
					w := min(i+1, qn+1-i)
					if i < index {
						low += w
					}
					total += w
				}
				e.encode(uint32(low), uint32(low+min(index+1, qn+1-index)), uint32(total))
			}
			if err := e.finish(); err != nil {
				t.Fatal(err)
			}

			d := newRangeDecoder(data[:])
			s := decodeCELTTheta(&d, 2, 400, 8, blocks)
			if s.angle != index*64 || d.rng != e.rng || s.cost != e.tellFrac()-8 {
				t.Fatalf("blocks=%d index=%d: %+v", blocks, index, s)
			}
			angle := math.Pi * float64(index) / (2 * qn)
			if math.Abs(float64(s.mid)/32768-math.Cos(angle)) > 0.00015 ||
				math.Abs(float64(s.side)/32768-math.Sin(angle)) > 0.00015 {
				t.Fatalf("gain: %+v", s)
			}
			if index == 0 && s.delta != -16384 || index == qn && s.delta != 16384 ||
				index == qn/2 && s.delta != 0 {
				t.Fatalf("delta: %+v", s)
			}
		}
	}

	// No symbol is transmitted if the budget cannot support theta.
	d := newRangeDecoder([]byte{0xff})
	before := d
	s := decodeCELTTheta(&d, 8, 24, 24, 1)
	if s != (celtTheta{mid: 32767, delta: -16384}) || d.rng != before.rng || d.tellFrac() != before.tellFrac() {
		t.Fatalf("implicit theta: %+v", s)
	}
}

func TestCELTPartitionReference(t *testing.T) {
	// Independent Python reference: direct cumulative angle weights,
	// combinatorial CWRS counts, and the libopus partition budget rules.
	data, err := os.ReadFile("testdata/celt_partition.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Data                       string
		Band, LM, Blocks, Budget   int
		Remaining, Left, Tell, Raw int
		RNG, Mask                  uint32
		Spectrum                   []float32
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for i, v := range vectors {
		payload, err := hex.DecodeString(v.Data)
		if err != nil {
			t.Fatal(err)
		}
		d := newRangeDecoder(payload)
		p := celtBandCoder{d: &d, band: v.Band, remaining: v.Remaining}
		var dst [celtMaxBandSize]float32
		n := (celtBands[v.Band+1] - celtBands[v.Band]) << v.LM
		mask := p.codePartition(dst[:n], v.Budget, v.LM, v.Blocks, 1, nil, 0)
		if d.failed || mask != v.Mask || p.remaining != v.Left || d.rng != v.RNG || d.tellFrac() != v.Tell || d.rawOffset != v.Raw {
			t.Fatalf("vector %d: remaining=%d/%d mask=%x/%x range=%x/%x tell=%d/%d raw=%d/%d failed=%v", i, p.remaining, v.Left, mask, v.Mask, d.rng, v.RNG, d.tellFrac(), v.Tell, d.rawOffset, v.Raw, d.failed)
		}
		for j, x := range dst[:n] {
			if math.Abs(float64(x-v.Spectrum[j])) > 2e-6 {
				t.Fatalf("vector %d coefficient %d: %g != %g", i, j, x, v.Spectrum[j])
			}
		}
	}
}

func FuzzCELTPartition(f *testing.F) {
	f.Add([]byte{0x64, 0x55, 0x12, 0x34, 0x99, 0x21, 0x55, 0x32}, uint8(20), uint8(3), true, uint16(900))
	f.Add([]byte{0, 0, 0, 0}, uint8(8), uint8(2), false, uint16(12))
	f.Fuzz(func(t *testing.T, data []byte, band, mode uint8, transient bool, budget uint16) {
		if len(data) > 1275 {
			return
		}
		i, lm := int(band)%celtBandCount, int(mode)%4
		n := (celtBands[i+1] - celtBands[i]) << lm
		if n < 2 {
			return
		}
		blocks := 1
		if transient {
			blocks <<= lm
		}
		d := newRangeDecoder(data)
		available := max(0, len(data)*64-d.tellFrac())
		p := celtBandCoder{d: &d, band: i, remaining: available}
		var dst [celtMaxBandSize]float32
		mask := p.codePartition(dst[:n], min(int(budget), available), lm, blocks, 1, nil, 0)
		if mask >= 1<<blocks {
			t.Fatalf("collapse mask %x for %d blocks", mask, blocks)
		}
		for _, x := range dst[:n] {
			if math.IsNaN(float64(x)) || math.Abs(float64(x)) > 1.001 {
				t.Fatalf("invalid coefficient: %g", x)
			}
		}
	})
}
