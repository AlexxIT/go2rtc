package opus

import (
	"math"
	"testing"
)

func TestCELTPulseCosts(t *testing.T) {
	var sizes [celtMaxBandSize + 1]bool
	for band := 0; band < celtBandCount; band++ {
		width := celtBands[band+1] - celtBands[band]
		for lm := -1; lm <= 3; lm++ {
			sizes[width<<(lm+1)>>1] = true
		}
	}

	// The pseudo-pulse sequence is defined by the standard CELT mode.
	counts := [...]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15,
		16, 18, 20, 22, 24, 26, 28, 30, 32, 36, 40, 44, 48, 52, 56, 60,
		64, 72, 80, 88, 96, 104, 112, 120, 128}
	for q, want := range counts {
		if k := celtPulseCount(q); k != want {
			t.Fatalf("q=%d: %d pulses, want %d", q, k, want)
		}
	}

	// FNV-1a over the size, maximum index and compressed costs of each
	// unique row of libopus 1.5.2 cache_bits50, in increasing size order.
	hash := uint32(2166136261)
	add := func(v int) { hash = (hash ^ uint32(v)) * 16777619 }
	for n := 1; n <= celtMaxBandSize; n++ {
		costs := celtPulseCosts[n]
		if (len(costs) != 0) != sizes[n] {
			t.Fatalf("unexpected cache size n=%d", n)
		}
		if !sizes[n] {
			continue
		}
		add(n)
		add(len(costs))
		for q, raw := range costs {
			add(int(raw))
			k := counts[q+1]
			var u [celtMaxPulses + 2]uint32
			total := celtPVQRow(n, k, &u)
			if total == 0 {
				t.Fatalf("invalid cached codebook n=%d k=%d", n, k)
			}
			// The reference integer logarithm rounds conservatively.
			want := int(math.Ceil(celtBit * math.Log2(float64(total))))
			cost := celtPulseCost(n, q+1)
			if cost < want || cost > want+1 {
				t.Fatalf("n=%d k=%d: cost %d, ideal %d", n, k, cost, want)
			}
		}
	}
	if hash != 0x7544646d {
		t.Fatalf("pulse cache hash: %08x", hash)
	}
}

func TestCELTPulseSelection(t *testing.T) {
	// Reference bits2pulses output from libopus rate.h, for every unique
	// cache row and every budget in [-16,288] (eighths of a bit).
	hash := uint32(2166136261)
	for n, costs := range celtPulseCosts {
		if len(costs) == 0 {
			continue
		}
		for bits := -16; bits <= 288; bits++ {
			q := celtBitsToPulses(n, bits)
			hash = (hash ^ uint32(q)) * 16777619

			cost := celtPulseCost(n, q)
			for _, remaining := range []int{-1, 0, 1, max(0, bits/2), cost - 1, cost, cost + 1, 256} {
				k, used := celtSelectPulses(n, bits, remaining)
				// Find the largest affordable codebook no greater than q.
				var want int
				for i := 1; i <= q; i++ {
					if celtPulseCost(n, i) <= remaining {
						want = i
					}
				}
				if k != celtPulseCount(want) || used != celtPulseCost(n, want) {
					t.Fatalf("n=%d bits=%d remaining=%d: k=%d cost=%d, want index %d", n, bits, remaining, k, used, want)
				}
			}
		}
	}
	if hash != 0xc9243c58 {
		t.Fatalf("pulse selection hash: %08x", hash)
	}
}

func TestCELTPulseSplit(t *testing.T) {
	for band := 0; band < celtBandCount; band++ {
		width := celtBands[band+1] - celtBands[band]
		for lm := -1; lm <= 3; lm++ {
			n := width << (lm + 1) >> 1
			if n == 0 {
				continue
			}
			limit := celtPulseCost(n, len(celtPulseCosts[n])) + 11
			if celtShouldSplit(n, lm, limit) {
				t.Fatalf("split at threshold: n=%d lm=%d", n, lm)
			}
			want := n > 2 && lm >= 0
			if celtShouldSplit(n, lm, limit+1) != want {
				t.Fatalf("split above threshold: n=%d lm=%d, want %t", n, lm, want)
			}
			if want && len(celtPulseCosts[n/2]) == 0 {
				t.Fatalf("missing child codebook n=%d lm=%d", n, lm)
			}
		}
	}
}

func BenchmarkCELTPulseSelection(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		celtSelectPulses(16, i&255, 180)
	}
}
