package opus

import (
	"errors"
	"math/bits"
)

var errRangeEncoderOverflow = errors.New("opus: range encoder overflow")

// rangeEncoder writes range symbols from the start of a fixed-size frame
// and raw bits from the end. The caller chooses the frame size and bit budget.
// https://datatracker.ietf.org/doc/html/rfc6716#section-5.1
// Symbol intervals, probability tables and bit counts are supplied by the codec.
type rangeEncoder struct {
	data []byte
	pos  int
	tail int
	rng  uint32
	val  uint32

	pending   int // byte awaiting carry propagation, or -1
	carryRun  int // number of following 0xFF bytes awaiting a carry
	raw       byte
	rawCount  int
	totalBits int
	failed    bool
}

func newRangeEncoder(data []byte) rangeEncoder {
	return rangeEncoder{
		data: data, tail: len(data), rng: 1 << 31, pending: -1, totalBits: 33,
	}
}

func (e *rangeEncoder) writeByte(b byte) {
	if e.pos == e.tail {
		e.failed = true
		return
	}
	e.data[e.pos] = b
	e.pos++
}

// carryOut delays output while a carry can still propagate through 0xFF bytes.
func (e *rangeEncoder) carryOut(v uint32) {
	if v == 255 {
		e.carryRun++
		return
	}

	carry := int(v >> 8)
	if e.pending >= 0 {
		e.writeByte(byte(e.pending + carry))
	}
	for ; e.carryRun > 0; e.carryRun-- {
		e.writeByte(byte(255 + carry))
	}
	e.pending = int(v & 255)
}

func (e *rangeEncoder) normalize() {
	for e.rng <= 1<<23 {
		e.carryOut(e.val >> 23)
		e.val = e.val << 8 & 0x7FFFFFFF
		e.rng <<= 8
		e.totalBits += 8
	}
}

// encode writes a symbol with cumulative frequency interval [low, high).
// The interval must be nonempty and total must be positive and <= 1<<23.
func (e *rangeEncoder) encode(low, high, total uint32) {
	scale := e.rng / total
	if low == 0 {
		e.rng -= scale * (total - high)
	} else {
		e.val += e.rng - scale*(total-low)
		e.rng = scale * (high - low)
	}
	e.normalize()
}

// encodeBit encodes a bit whose probability of being 1 is 1/(2^logp).
// logp must be in [1, 23].
func (e *rangeEncoder) encodeBit(one bool, logp uint) {
	total := uint32(1) << logp
	if one {
		e.encode(total-1, total, total)
	} else {
		e.encode(0, total-1, total)
	}
}

// encodeICDF uses the same descending inverse CDF as decodeICDF.
func (e *rangeEncoder) encodeICDF(symbol int, table []uint8, precision uint) {
	total := uint32(1) << precision
	var low uint32
	if symbol != 0 {
		low = total - uint32(table[symbol-1])
	}
	e.encode(low, total-uint32(table[symbol]), total)
}

// encodeUint encodes a uniform integer in [0, total).
func (e *rangeEncoder) encodeUint(v, total uint32) {
	if total == 1 {
		return
	}

	n := bits.Len32(total-1) - 8
	if n <= 0 {
		e.encode(v, v+1, total)
		return
	}

	hi := v >> n
	e.encode(hi, hi+1, (total-1)>>n+1)
	e.rawBits(v&(1<<n-1), n)
}

// rawBits writes up to 32 bits, least significant bit first, from the end of
// the frame. The value must fit in n bits.
func (e *rangeEncoder) rawBits(v uint32, n int) {
	e.totalBits += n
	for n > 0 {
		count := min(8-e.rawCount, n)
		e.raw |= byte(v&(1<<count-1)) << e.rawCount
		e.rawCount += count
		v >>= count
		n -= count

		if e.rawCount == 8 {
			if e.pos == e.tail {
				e.failed = true
				return
			}
			e.tail--
			e.data[e.tail] = e.raw
			e.raw, e.rawCount = 0, 0
		}
	}
}

func (e *rangeEncoder) tell() int {
	return e.totalBits - bits.Len32(e.rng)
}

func (e *rangeEncoder) tellFrac() int {
	return rangeTellFrac(e.rng, e.totalBits)
}

// finish terminates the stream once, using the shortest prefix that lies
// entirely inside the final range. Unused low bits may hold raw CELT bits.
// The whole destination buffer is the encoded frame, including zero padding.
func (e *rangeEncoder) finish() error {
	if e.failed {
		return errRangeEncoderOverflow
	}

	n := 32 - bits.Len32(e.rng)
	mask := uint32(0x7FFFFFFF) >> n
	end := (e.val + mask) &^ mask
	if end|mask >= e.val+e.rng {
		n++
		mask >>= 1
		end = (e.val + mask) &^ mask
	}
	for n > 0 {
		e.carryOut(end >> 23)
		end = end << 8 & 0x7FFFFFFF
		n -= 8
	}
	if e.pending >= 0 || e.carryRun != 0 {
		e.carryOut(0)
	}

	if e.failed || (e.rawCount != 0 && (e.tail == 0 || e.pos == e.tail && e.rawCount > -n)) {
		return errRangeEncoderOverflow
	}

	clear(e.data[e.pos:e.tail])
	if e.rawCount != 0 {
		e.data[e.tail-1] |= e.raw
	}
	return nil
}
