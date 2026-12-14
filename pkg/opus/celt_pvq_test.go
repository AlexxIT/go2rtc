package opus

import (
	"math"
	"math/rand"
	"testing"
)

// Count vectors by choosing the nonzero positions, assigning their signs,
// and distributing k pulses among them. This is independent of the U row.
func testCELTPVQCount(n, k int) uint64 {
	if k == 0 {
		return 1
	}
	var total uint64
	chooseN, chooseK := uint64(1), uint64(1)
	for j := 1; j <= min(n, k); j++ {
		chooseN = chooseN * uint64(n-j+1) / uint64(j)
		if j > 1 {
			chooseK = chooseK * uint64(k-j+1) / uint64(j-1)
		}
		total += chooseN * chooseK << j
	}
	return total
}

// The index of a vector can be built from right to left by counting
// the vectors preceding each coefficient in the CWRS ordering.
func testCELTPVQIndex(y []int) (index, total uint32) {
	var k int
	var rank uint64
	for j := len(y) - 1; j >= 0; j-- {
		n := len(y) - j
		if k > 0 {
			rank += (testCELTPVQCount(n-1, k-1) + testCELTPVQCount(n, k-1)) / 2
		}
		v := y[j]
		if v < 0 {
			k -= v
			rank += (testCELTPVQCount(n-1, k) + testCELTPVQCount(n, k)) / 2
		} else {
			k += v
		}
	}
	return uint32(rank), uint32(testCELTPVQCount(len(y), k))
}

func testCELTPVQDecode(t *testing.T, n, k int, index, total uint32) {
	t.Helper()
	var data [8]byte
	e := newRangeEncoder(data[:])
	e.encodeUint(index, total)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}

	d := newRangeDecoder(data[:])
	var pulses [celtMaxBandSize]int
	if !decodeCELTPulses(&d, pulses[:n], k) {
		t.Fatalf("decode n=%d k=%d index=%d", n, k, index)
	}
	if d.rng != e.rng || d.tellFrac() != e.tellFrac() {
		t.Fatal("range mismatch")
	}

	var sum int
	for _, v := range pulses[:n] {
		if v < 0 {
			v = -v
		}
		sum += v
	}
	gotIndex, gotTotal := testCELTPVQIndex(pulses[:n])
	if sum != k || gotIndex != index || gotTotal != total {
		t.Fatalf("n=%d k=%d index=%d/%d: %v, L1=%d, rank=%d/%d", n, k, index, total, pulses[:n], sum, gotIndex, gotTotal)
	}

	var encoded [8]byte
	encoder := newRangeEncoder(encoded[:])
	if !encodeCELTPulses(&encoder, pulses[:n], k) || encoder.finish() != nil {
		t.Fatal("encode failed")
	}
	if encoded != data || encoder.rng != e.rng || encoder.tellFrac() != e.tellFrac() {
		t.Fatalf("encoded index mismatch n=%d k=%d index=%d", n, k, index)
	}

	var spectrum [celtMaxBandSize]float32
	normalizeCELTPulses(spectrum[:n], pulses[:n])
	var energy float64
	for _, v := range spectrum[:n] {
		energy += float64(v) * float64(v)
	}
	if k == 0 && energy != 0 || k > 0 && math.Abs(energy-1) > 1e-6 {
		t.Fatalf("energy = %g", energy)
	}
}

func TestCELTPVQExhaustive(t *testing.T) {
	for n := 1; n <= 6; n++ {
		for k := 0; k <= 6; k++ {
			total := uint32(testCELTPVQCount(n, k))
			for index := uint32(0); index < total; index++ {
				testCELTPVQDecode(t, n, k, index, total)
			}
		}
	}
}

func TestCELTPVQStandardCodebooks(t *testing.T) {
	// All unsplit band dimensions, including half bands from recursive splits.
	var sizes [celtMaxBandSize + 1]bool
	for band := 0; band < celtBandCount; band++ {
		width := celtBands[band+1] - celtBands[band]
		for lm := -1; lm <= 3; lm++ {
			sizes[width<<(lm+1)>>1] = true
		}
	}

	rng := rand.New(rand.NewSource(1))
	for n := 1; n <= celtMaxBandSize; n++ {
		if !sizes[n] {
			continue
		}
		for q := 1; q <= 40; q++ {
			k := celtPulseCount(q)
			var u [celtMaxPulses + 2]uint32
			total := celtPVQRow(n, k, &u)
			if total == 0 {
				// The codebook size grows monotonically with k for n > 1.
				if n == 1 || testCELTPVQCount(n, k) <= math.MaxUint32 {
					t.Fatalf("unexpected overflow n=%d k=%d", n, k)
				}
				break
			}
			if uint64(total) != testCELTPVQCount(n, k) {
				t.Fatalf("incorrect count n=%d k=%d: %d", n, k, total)
			}
			for _, index := range []uint32{0, total - 1, total / 2, rng.Uint32() % total} {
				testCELTPVQDecode(t, n, k, index, total)
			}
		}
	}
}

func TestCELTPVQInvalidCodebook(t *testing.T) {
	for _, v := range [][2]int{{0, 1}, {177, 1}, {2, -1}, {2, 129}, {176, 128}} {
		d := newRangeDecoder([]byte{0})
		before := d
		if decodeCELTPulses(&d, make([]int, v[0]), v[1]) || d.rng != before.rng || d.tell() != before.tell() {
			t.Fatalf("invalid codebook accepted: %v", v)
		}
	}
}

func FuzzCELTPVQ(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0}, uint8(6), uint8(3))
	f.Add([]byte{255, 255, 255, 255}, uint8(14), uint8(12))
	f.Fuzz(func(t *testing.T, data []byte, n, k uint8) {
		var pulses [celtMaxBandSize]int
		size := int(n)%len(pulses) + 1
		d := newRangeDecoder(data)
		if !decodeCELTPulses(&d, pulses[:size], int(k)) {
			return
		}
		var sum int
		for _, v := range pulses[:size] {
			if v < 0 {
				v = -v
			}
			sum += v
		}
		if sum != int(k) {
			t.Fatalf("L1=%d, want %d", sum, k)
		}
	})
}

func BenchmarkCELTPVQ(b *testing.B) {
	for _, v := range []struct {
		name string
		n, k int
	}{{"n16k8", 16, 8}, {"n176k4", 176, 4}, {"n2k128", 2, 128}} {
		b.Run(v.name, func(b *testing.B) {
			var u [celtMaxPulses + 2]uint32
			total := celtPVQRow(v.n, v.k, &u)
			if total == 0 {
				b.Fatal("invalid benchmark codebook")
			}
			var data [8]byte
			e := newRangeEncoder(data[:])
			e.encodeUint(total/3, total)
			if err := e.finish(); err != nil {
				b.Fatal(err)
			}
			var pulses [celtMaxBandSize]int
			var spectrum [celtMaxBandSize]float32
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				d := newRangeDecoder(data[:])
				if !decodeCELTPulses(&d, pulses[:v.n], v.k) {
					b.Fatal("invalid PVQ vector")
				}
				normalizeCELTPulses(spectrum[:v.n], pulses[:v.n])
			}
		})
	}
}
