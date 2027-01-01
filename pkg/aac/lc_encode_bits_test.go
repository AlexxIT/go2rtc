package aac

import (
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

func TestLCSpectralEncoding(t *testing.T) {
	var c lcEncodeChannel
	for book := 1; book <= 11; book++ {
		radix, shift, dim := lcBookParams(book)
		for symbol := range lcCodebooks[book] {
			v := symbol
			for j := dim - 1; j >= 0; j-- {
				x := v%radix - shift
				v /= radix
				if shift == 0 && j%2 != 0 {
					x = -x
				}
				c.quant[j] = int16(x)
			}
			w := bits.NewWriter(nil)
			n := c.bandBits([]int{0, dim}, 1, 0, book, w)
			if n != c.bandBits([]int{0, dim}, 1, 0, book, nil) || len(w.Bytes()) != (n+7)/8 {
				t.Fatalf("book %d symbol %d: inconsistent bit count", book, symbol)
			}
			var got [4]int16
			if err := lcSpectral(bits.NewReader(w.Bytes()), book, got[:dim]); err != nil || !slices.Equal(got[:dim], c.quant[:dim]) {
				t.Fatalf("book %d symbol %d: %v, %v", book, symbol, got, err)
			}
		}
	}
	// The maximum permitted escape magnitudes must round-trip with both signs.
	for _, pair := range [][2]int16{{16, -16}, {8191, -8191}, {-127, 256}} {
		copy(c.quant[:], pair[:])
		w := bits.NewWriter(nil)
		c.bandBits([]int{0, 2}, 1, 0, 11, w)
		var got [2]int16
		if err := lcSpectral(bits.NewReader(w.Bytes()), 11, got[:]); err != nil || got != pair {
			t.Fatalf("escape %v: %v, %v", pair, got, err)
		}
	}
}

func TestLCBookCosts(t *testing.T) {
	tables := lcBookCosts()
	var c lcEncodeChannel
	for book := 1; book <= 11; book += 2 {
		radix, shift, dim := lcBookParams(book)
		for symbol := range lcCodebooks[book] {
			v := symbol
			for j := dim - 1; j >= 0; j-- {
				x := v%radix - shift
				v /= radix
				if book == 11 && x == 16 {
					x = 8191
				}
				if shift == 0 && j%2 != 0 {
					x = -x
				}
				c.quant[j] = int16(x)
			}
			bands := []int{0, dim}
			n, alt := c.bandCost(bands, 1, 0, book, tables[book/2])
			if want := c.bandBits(bands, 1, 0, book, nil); n != want {
				t.Fatalf("book %d symbol %d: %d != %d", book, symbol, n, want)
			}
			if book != 11 {
				if want := c.bandBits(bands, 1, 0, book+1, nil); alt != want {
					t.Fatalf("book %d symbol %d: %d != %d", book+1, symbol, alt, want)
				}
			}
		}
	}
	// Verify that even the largest escape costs cannot carry into the upper half.
	for i := range c.quant {
		c.quant[i] = -8191
	}
	bands := []int{0, AUTime}
	n, _ := c.bandCost(bands, 1, 0, 11, tables[5])
	if want := c.bandBits(bands, 1, 0, 11, nil); n != want {
		t.Fatalf("full frame: %d != %d", n, want)
	}
}

// A band that quantizes to zero must not emit stale coefficients from an
// earlier iteration. The precomputed peak must select the same codebook as
// inspecting every quantized coefficient, including at the rounding boundary.
func TestLCQuantizePeak(t *testing.T) {
	var c lcEncodeChannel
	bands := []int{0, 4}
	c.base[0] = 100
	c.pow[0], c.pow[1], c.pow[2], c.pow[3] = .499, .5, 1, 2
	c.spec[1] = -1
	c.peak[0] = 2
	for offset := -100; offset <= 155; offset++ {
		c.quantize(bands, 1, offset)
		factor := lcQuantFactors()[100+offset]
		peak := int(min(float32(8191), c.peak[0]*factor+.5))
		if peak == 0 {
			if c.maxSFB != 0 || c.books[0] != 0 || c.cost[0] != 0 {
				t.Fatalf("offset %d: nonzero band", offset)
			}
			continue
		}
		for k := range 4 {
			want := int16(min(float32(8191), c.pow[k]*factor+.5))
			if c.spec[k] < 0 {
				want = -want
			}
			if c.quant[k] != want {
				t.Fatalf("offset %d: coefficient %d: %d != %d", offset, k, c.quant[k], want)
			}
		}
		if book := int(c.books[0]); book == 0 || int(c.cost[0]) != c.bandBits(bands, 1, 0, book, nil) {
			t.Fatalf("offset %d: invalid band cost", offset)
		}
	}
}
