package aac

import (
	"math"
	stdbits "math/bits"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// Quantize and count the complete access unit.
func (e *Encoder) quantize(bands []int, windows, offset int) int {
	n := 7 + 3 // element type/tag and END
	maxSFB := 0
	for ch := range e.ch {
		c := &e.ch[ch]
		c.quantize(bands, windows, offset)
		maxSFB = max(maxSFB, c.maxSFB)
	}
	infoBits := 11
	if windows == 8 {
		infoBits = 15
	}
	if e.channels == 2 {
		n += 1 + infoBits + 2
		if e.msMask(maxSFB) == 1 {
			n += maxSFB
		}
		for ch := range e.ch {
			c := &e.ch[ch]
			for s := c.maxSFB; s < maxSFB; s++ {
				c.books[s] = 0
				c.cost[s] = 0
			}
			c.maxSFB = maxSFB
		}
	} else {
		n += infoBits
	}
	for ch := range e.ch {
		n += 8 + e.ch[ch].writeData(nil, bands, windows) // global_gain and channel data
	}
	return (n + 7) &^ 7
}

func (c *lcEncodeChannel) quantize(bands []int, windows, offset int) {
	c.maxSFB = 0
	width := AUTime / windows
	last := -1
	factors := lcQuantFactors()
	costs := lcBookCosts()
	for s := 0; s < len(bands)-1; s++ {
		sf := max(0, min(255, int(c.base[s])+offset))
		if last >= 0 {
			sf = max(last-60, min(last+60, sf))
		}
		factor := factors[sf]
		c.scale[s] = byte(sf)
		c.books[s] = 0
		c.cost[s] = 0
		// If the largest coefficient rounds to zero, the entire band is
		// ZERO_HCB. No quantized coefficients will be read for this band.
		peak := int(min(float32(8191), c.peak[s]*factor+.5))
		if peak == 0 {
			continue
		}
		for w := 0; w < windows; w++ {
			for k := w*width + bands[s]; k < w*width+bands[s+1]; k++ {
				v := int(min(float32(8191), c.pow[k]*factor+.5))
				if c.spec[k] < 0 {
					v = -v
				}
				c.quant[k] = int16(v)
			}
		}
		if last < 0 {
			c.gain = sf
		}
		last = sf
		c.maxSFB = s + 1
		best, bestBits := byte(11), int(^uint(0)>>1)
		for book := 1; book <= 11; book += 2 {
			if peak > lcBookMax[book/2] {
				continue
			}
			n, alt := c.bandCost(bands, windows, s, book, costs[book/2])
			if n < bestBits {
				best, bestBits = byte(book), n
			}
			if book != 11 && alt < bestBits {
				best, bestBits = byte(book+1), alt
			}
		}
		c.cost[s] = uint16(bestBits) // at most 1024 coefficients, < 65536 bits
		c.books[s] = best
	}
	if last < 0 {
		c.gain = 0
	}
}

var lcBookMax = [...]int{1, 2, 4, 7, 12, 8191}

// Quantization factors depend only on the 8-bit scalefactor.
var lcQuantFactors = sync.OnceValue(func() *[256]float32 {
	a := new([256]float32)
	for i := range a {
		a[i] = float32(math.Exp2(-float64(i-100) * 3 / 16))
	}
	return a
})

// Adjacent codebooks have identical tuple dimensions, radix and sign coding.
// Pack their bit lengths (including sign bits) in two 16-bit halves, so one
// traversal counts both books. Even a full frame cannot overflow either half.
// Escape suffixes in book 11 are counted separately.
var lcBookCosts = sync.OnceValue(func() *[6][]uint32 {
	tables := new([6][]uint32)
	for book := 1; book <= 11; book += 2 {
		radix, shift, dim := lcBookParams(book)
		a := make([]uint32, len(lcCodebooks[book]))
		for symbol, word := range lcCodebooks[book] {
			signs := uint32(0)
			if shift == 0 {
				v := symbol
				for range dim {
					if v%radix != 0 {
						signs++
					}
					v /= radix
				}
			}
			a[symbol] = (word >> 19) + signs
			if book != 11 {
				a[symbol] |= ((lcCodebooks[book+1][symbol] >> 19) + signs) << 16
			}
		}
		tables[book/2] = a
	}
	return tables
})

func (c *lcEncodeChannel) bandCost(bands []int, windows, s, book int, costs []uint32) (int, int) {
	width := AUTime / windows
	var total uint32
	extra := 0
	for w := 0; w < windows; w++ {
		q := c.quant[w*width+bands[s] : w*width+bands[s+1]]
		// These are the same tuple indices as bandBits. Specialize the small
		// fixed dimensions here to avoid per-coefficient branches in the search.
		switch book {
		case 1: // signed quads, radix 3
			for k := 0; k < len(q); k += 4 {
				x := ((int(q[k])*3+int(q[k+1]))*3+int(q[k+2]))*3 + int(q[k+3]) + 40
				total += costs[x]
			}
		case 3: // unsigned quads, radix 3
			for k := 0; k < len(q); k += 4 {
				x := ((lcAbs(int(q[k]))*3+lcAbs(int(q[k+1])))*3+lcAbs(int(q[k+2])))*3 + lcAbs(int(q[k+3]))
				total += costs[x]
			}
		case 5: // signed pairs, radix 9
			for k := 0; k < len(q); k += 2 {
				total += costs[int(q[k])*9+int(q[k+1])+40]
			}
		case 7, 9: // unsigned pairs
			radix, _, _ := lcBookParams(book)
			for k := 0; k < len(q); k += 2 {
				total += costs[lcAbs(int(q[k]))*radix+lcAbs(int(q[k+1]))]
			}
		case 11: // unsigned pairs with escape suffixes
			for k := 0; k < len(q); k += 2 {
				a, b := lcAbs(int(q[k])), lcAbs(int(q[k+1]))
				if a >= 16 {
					extra += 2*stdbits.Len16(uint16(a)) - 5
					a = 16
				}
				if b >= 16 {
					extra += 2*stdbits.Len16(uint16(b)) - 5
					b = 16
				}
				total += costs[a*17+b]
			}
		}
	}
	return int(total&0xffff) + extra, int(total >> 16)
}

func lcWrite(w *bits.Writer, v, n int) int {
	if w != nil {
		w.WriteBits(uint32(v), byte(n))
	}
	return n
}
func lcWord(w *bits.Writer, book, symbol int) int {
	v := lcCodebooks[book][symbol]
	return lcWrite(w, int(v&0x7ffff), int(v>>19))
}
func lcAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// bandBits uses the same normative codebooks as the decoder. A nil writer
// counts the bits without emitting them.
func (c *lcEncodeChannel) bandBits(bands []int, windows, s, book int, w *bits.Writer) int {
	if book == 0 {
		return 0
	}
	radix, shift, dim := lcBookParams(book)
	n, width := 0, AUTime/windows
	for win := 0; win < windows; win++ {
		for k := win*width + bands[s]; k < win*width+bands[s+1]; k += dim {
			symbol := 0
			for j := 0; j < dim; j++ {
				v := int(c.quant[k+j])
				if shift == 0 {
					v = lcAbs(v)
					if book == 11 {
						v = min(16, v)
					}
				}
				symbol = symbol*radix + v + shift
			}
			n += lcWord(w, book, symbol)
			if shift == 0 {
				for j := 0; j < dim; j++ {
					v := c.quant[k+j]
					if v != 0 {
						sign := 0
						if v < 0 {
							sign = 1
						}
						n += lcWrite(w, sign, 1)
					}
				}
			}
			if book == 11 {
				for j := 0; j < dim; j++ {
					v := lcAbs(int(c.quant[k+j]))
					if v < 16 {
						continue
					}
					size := 4
					for v >= 1<<(size+1) {
						n += lcWrite(w, 1, 1)
						size++
					}
					n += lcWrite(w, 0, 1)
					n += lcWrite(w, v-(1<<size), size)
				}
			}
		}
	}
	return n
}

func (c *lcEncodeChannel) writeData(w *bits.Writer, bands []int, windows int) int {
	n := 0
	sectionBits := 5
	if windows == 8 {
		sectionBits = 3
	}
	escape := (1 << sectionBits) - 1
	for s := 0; s < c.maxSFB; {
		book := c.books[s]
		end := s + 1
		for end < c.maxSFB && c.books[end] == book {
			end++
		}
		n += lcWrite(w, int(book), 4)
		count := end - s
		for count >= escape {
			n += lcWrite(w, escape, sectionBits)
			count -= escape
		}
		n += lcWrite(w, count, sectionBits)
		s = end
	}
	last := c.gain
	for s := 0; s < c.maxSFB; s++ {
		if c.books[s] != 0 {
			n += lcWord(w, 0, int(c.scale[s])-last+60)
			last = int(c.scale[s])
		}
	}
	n += lcWrite(w, 0, 3) // no pulse, TNS or gain control
	for s := 0; s < c.maxSFB; s++ {
		if w == nil {
			n += int(c.cost[s])
		} else {
			n += c.bandBits(bands, windows, s, int(c.books[s]), w)
		}
	}
	return n
}

func (e *Encoder) writeInfo(w *bits.Writer, maxSFB int) {
	w.WriteBit(0)
	w.WriteBits8(byte(e.seq), 2)
	w.WriteBit(0) // sine
	if e.seq == lcShort {
		w.WriteBits8(byte(maxSFB), 4)
		w.WriteBits8(127, 7)
	} else {
		w.WriteBits8(byte(maxSFB), 6)
		w.WriteBit(0)
	}
}
func (e *Encoder) writeChannel(w *bits.Writer, c *lcEncodeChannel, bands []int, windows int, common bool) {
	w.WriteBits8(byte(c.gain), 8)
	if !common {
		e.writeInfo(w, c.maxSFB)
	}
	c.writeData(w, bands, windows)
}
func (e *Encoder) msMask(maxSFB int) int {
	count := 0
	for _, v := range e.ms[:maxSFB] {
		if v {
			count++
		}
	}
	if count == 0 {
		return 0
	}
	if count == maxSFB {
		return 2
	}
	return 1
}
