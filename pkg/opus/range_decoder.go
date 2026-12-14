package opus

import "math/bits"

// rangeDecoder is shared by the SILK and CELT layers of an Opus frame.
// https://datatracker.ietf.org/doc/html/rfc6716#section-4.1
// Probability tables and bit counts are supplied by the codec, not the input.
type rangeDecoder struct {
	data []byte
	pos  int
	last byte
	rng  uint32
	val  uint32

	rawOffset int // number of raw bits read from the end of the frame
	totalBits int // includes bits buffered in rng
	failed    bool
}

func newRangeDecoder(data []byte) rangeDecoder {
	d := rangeDecoder{data: data, rng: 128, totalBits: 9}
	d.last = d.readByte()
	d.val = 127 - uint32(d.last>>1)
	d.normalize()
	return d
}

func (d *rangeDecoder) readByte() byte {
	// Range decoding uses zero padding after the end of the frame.
	if d.pos >= len(d.data) {
		return 0
	}
	b := d.data[d.pos]
	d.pos++
	return b
}

func (d *rangeDecoder) normalize() {
	for d.rng <= 1<<23 {
		d.rng <<= 8
		b := d.readByte()
		sym := d.last<<7 | b>>1
		d.last = b
		d.val = (d.val<<8 | uint32(^sym)) & 0x7FFFFFFF
		d.totalBits += 8
	}
}

// decode locates a symbol in a cumulative frequency distribution. The caller
// must then update the decoder with the corresponding interval [low, high).
// total must be in [1, 65535].
func (d *rangeDecoder) decode(total uint32) uint32 {
	return total - min(d.val/(d.rng/total)+1, total)
}

func (d *rangeDecoder) update(low, high, total uint32) {
	scale := d.rng / total
	offset := scale * (total - high)
	d.val -= offset
	if low == 0 {
		d.rng -= offset
	} else {
		d.rng = scale * (high - low)
	}
	d.normalize()
}

// decodeBit decodes a bit whose probability of being 1 is 1/(2^logp).
// logp must be in [1, 23].
func (d *rangeDecoder) decodeBit(logp uint) bool {
	split := d.rng >> logp
	one := d.val < split
	if one {
		d.rng = split
	} else {
		d.val -= split
		d.rng -= split
	}
	d.normalize()
	return one
}

// decodeICDF decodes a symbol using a descending inverse CDF ending in zero.
// precision is the base-2 logarithm of the total frequency (at most 8).
func (d *rangeDecoder) decodeICDF(table []uint8, precision uint) int {
	scale := d.rng >> precision
	upper := d.rng
	for i, f := range table {
		lower := scale * uint32(f)
		if d.val >= lower {
			d.val -= lower
			d.rng = upper - lower
			d.normalize()
			return i
		}
		upper = lower
	}
	panic("opus: invalid inverse CDF")
}

// decodeUint decodes a uniform integer in [0, total), where total is positive.
// Large alphabets use raw bits for the low part of the integer.
func (d *rangeDecoder) decodeUint(total uint32) uint32 {
	if total == 1 {
		return 0
	}

	n := bits.Len32(total-1) - 8
	if n <= 0 {
		v := d.decode(total)
		d.update(v, v+1, total)
		return v
	}

	hi := (total-1)>>n + 1
	v := d.decode(hi)
	d.update(v, v+1, hi)
	v = v<<n | d.rawBits(n)
	if v >= total {
		d.failed = true
		return total - 1
	}
	return v
}

// rawBits reads up to 32 bits, least significant bit first, from the end of
// the frame. The range decoder may read ahead into the same bytes.
func (d *rangeDecoder) rawBits(n int) uint32 {
	var v uint32
	for shift := 0; shift < n; {
		i := len(d.data) - 1 - d.rawOffset/8
		if i < 0 {
			d.failed = true
			break
		}

		offset := d.rawOffset % 8
		count := min(8-offset, n-shift)
		part := uint32(d.data[i]>>offset) & (1<<count - 1)
		v |= part << shift
		d.rawOffset += count
		shift += count
	}
	d.totalBits += n
	return v
}

// tell returns the conservative number of bits consumed, including the bit
// reserved for range encoder termination.
func (d *rangeDecoder) tell() int {
	return d.totalBits - bits.Len32(d.rng)
}

// tellFrac reports bit usage in eighths of a bit, using the integer logarithm
// approximation required by the CELT bit allocation algorithm.
func (d *rangeDecoder) tellFrac() int {
	return rangeTellFrac(d.rng, d.totalBits)
}

func rangeTellFrac(rng uint32, totalBits int) int {
	lg := bits.Len32(rng)
	r := rng >> (lg - 16)
	for i := 0; i < 3; i++ {
		r = r * r >> 15
		b := r >> 16
		lg = lg*2 + int(b)
		r >>= b
	}
	return totalBits*8 - lg
}
