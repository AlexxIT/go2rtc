package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestSILKQuantizeGains(t *testing.T) {
	for _, tc := range []struct {
		name     string
		previous int
		target   [4]int32
		want     [4]int
	}{
		{"constant", 0, [4]int32{silkGainQ16(32), silkGainQ16(32), silkGainQ16(32), silkGainQ16(32)}, [4]int{32, 32, 32, 32}},
		{"silence", 0, [4]int32{}, [4]int{0, 0, 0, 0}},
		{"drop", 63, [4]int32{}, [4]int{47, 43, 39, 35}},
		{"rise", 0, [4]int32{0, math.MaxInt32, math.MaxInt32, math.MaxInt32}, [4]int{0, 63, 63, 63}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			symbols, gains, last := quantizeSILKGains(tc.target, tc.previous)
			for i, index := range tc.want {
				if gains[i] != silkGainQ16(index) {
					t.Fatalf("subframe %d: gain %d, want index %d (symbols %v)", i, gains[i], index, symbols)
				}
			}
			if last != tc.want[3] {
				t.Fatalf("last index %d, want %d", last, tc.want[3])
			}
			if tc.name == "constant" && symbols != ([4]int{32, 4, 4, 4}) {
				t.Fatalf("constant gain symbols %v", symbols)
			}
		})
	}
}

// Check the selected gains against every legal symbol using an independent
// expression for delta reconstruction and logarithmic error.
func checkSILKGainQuantization(t *testing.T, target [4]int32, previous int) {
	t.Helper()
	symbols, gains, last := quantizeSILKGains(target, previous)
	start := previous
	for i, symbol := range symbols {
		end := 40
		if i == 0 {
			end = 63
		}
		if symbol < 0 || symbol > end {
			t.Fatalf("invalid gain symbol %d", symbol)
		}
		indexFor := func(s int) int {
			if i == 0 {
				return max(s, previous-16)
			}
			delta := s - 4
			threshold := previous + 8
			if delta > threshold {
				delta = 2*delta - threshold
			}
			return min(63, max(0, previous+delta))
		}
		index := indexFor(symbol)
		if gains[i] != silkGainQ16(index) {
			t.Fatalf("gain mismatch at subframe %d", i)
		}
		want := float64(max(1, target[i]))
		err := math.Abs(math.Log(float64(gains[i]) / want))
		for s := 0; s <= end; s++ {
			other := math.Abs(math.Log(float64(silkGainQ16(indexFor(s))) / want))
			if other+1e-12 < err {
				t.Fatalf("subframe %d: symbol %d better than %d (target %d, previous %d)", i, s, symbol, target[i], previous)
			}
		}
		previous = index
	}
	if last != previous {
		t.Fatal("last index mismatch")
	}

	// Exercise the actual frame writer and decoder with matching history.
	var buf [256]byte
	e := newRangeEncoder(buf[:])
	if err := encodeSILKFrame(&e, symbols, silkLSFIndices{interp: 4}, 0, 0, &[320]int16{}); err != nil {
		t.Fatal(err)
	}
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf[:e.pos])
	h := decodeSILKHeader(&d, 1, 1)
	signal, _ := decodeSILKFrameType(&d, h.vad[0] != 0)
	got, gotLast := decodeSILKGains(&d, signal, 4, false, start)
	if got != gains || gotLast != last {
		t.Fatalf("gain round-trip: %v/%d, want %v/%d", got, gotLast, gains, last)
	}
}

func TestSILKQuantizeGainSearch(t *testing.T) {
	for previous := 0; previous < 64; previous++ {
		for index := 0; index < 64; index++ {
			checkSILKGainQuantization(t, [4]int32{silkGainQ16(index), silkGainQ16(63 - index), silkGainQ16(previous), 0}, previous)
		}
	}
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 256; i++ {
		var target [4]int32
		for j := range target {
			target[j] = int32(rng.Uint32())
		}
		checkSILKGainQuantization(t, target, rng.Intn(64))
	}
}

func FuzzSILKQuantizeGains(f *testing.F) {
	f.Add(int32(0), int32(math.MaxInt32), int32(65536), int32(-1), byte(63))
	f.Fuzz(func(t *testing.T, a, b, c, d int32, previous byte) {
		checkSILKGainQuantization(t, [4]int32{a, b, c, d}, int(previous&63))
	})
}

func BenchmarkSILKQuantizeGains(b *testing.B) {
	target := [4]int32{1234567, 3210987, 678901, 3456789}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		quantizeSILKGains(target, i&63)
	}
}
