package nut

import (
	"bufio"
	"io"
	"math"
	"sync"
)

// fieldReader reads NUT's big-endian base-128 integers.
// A sticky error makes parsing a bounded header concise without hiding truncation.
type fieldReader struct {
	r   *bufio.Reader
	buf []byte
	err error
	crc uint32
}

// readByte consumes one byte from the selected source. Buffered headers are
// parsed in place, while frame fields are read directly from the stream.
// The caller is responsible for updating the CRC and sticky error.
func (f *fieldReader) readByte() (byte, error) {
	if f.r != nil {
		return f.r.ReadByte()
	}

	if len(f.buf) == 0 {
		return 0, io.EOF
	}

	b := f.buf[0]
	f.buf = f.buf[1:]
	return b, nil
}

// readUint64 decodes a big-endian base-128 unsigned integer up to max.
// Each byte contributes seven bits; the high bit signals another byte.
// At most ten bytes are accepted, including leading zero groups.
func (f *fieldReader) readUint64(max uint64) uint64 {
	if f.err != nil {
		return 0
	}

	var v uint64
	for range 10 {
		b, err := f.readByte()
		if err != nil {
			f.err = err
			return 0
		}

		f.crc = crcByte(f.crc, b)

		// Check before shifting: a wrapped accumulator could otherwise pass max.
		if v > max>>7 {
			f.err = errInvalid
			return 0
		}

		v = v<<7 | uint64(b&127)
		if b&128 == 0 {
			if v > max {
				f.err = errInvalid
				return 0
			}
			return v
		}
	}

	f.err = errInvalid
	return 0
}

// readUint32 decodes the same representation as readUint64, but accumulates
// the value using 32-bit arithmetic. A field-specific maximum is checked
// before the result can be narrowed to a smaller integer type.
func (f *fieldReader) readUint32(max uint32) uint32 {
	if f.err != nil {
		return 0
	}

	var v uint32
	// Keep the same ten-byte limit as readUint64, including leading zero groups.
	for range 10 {
		b, err := f.readByte()
		if err != nil {
			f.err = err
			return 0
		}

		f.crc = crcByte(f.crc, b)

		if v > max>>7 {
			f.err = errInvalid
			return 0
		}

		v = v<<7 | uint32(b&127)
		if b&128 == 0 {
			if v > max {
				f.err = errInvalid
				return 0
			}
			return v
		}
	}

	f.err = errInvalid
	return 0
}

// skipUint validates and skips a varint without reconstructing its value.
// Skipped fields still contribute to the frame header CRC.
func (f *fieldReader) skipUint() {
	if f.err != nil {
		return
	}

	var first byte
	for i := range 10 {
		b, err := f.readByte()
		if err != nil {
			f.err = err
			return
		}

		f.crc = crcByte(f.crc, b)

		// Ten groups contain 70 bits; only one bit in the first group
		// may be set if the value is to fit in uint64.
		if i == 0 {
			first = b & 127
		} else if i == 9 && first > 1 {
			break
		}

		if b&128 == 0 {
			return
		}
	}

	f.err = errInvalid
}

// readInt16 decodes NUT's signed varint representation: 0, 1, -1, 2, -2, ...
// The unsigned value 65536 represents -32768; 65535 is out of range.
func (f *fieldReader) readInt16() int16 {
	v := f.readUint32(1 << 16)
	n := -int32(v >> 1)
	if v&1 != 0 {
		n = int32(v>>1) + 1
	}

	if n > math.MaxInt16 {
		f.err = errInvalid
		return 0
	}
	return int16(n)
}

// readBytes returns a bounded view of a previously validated header, not a
// copy. The header CRC has already been checked by readHeader, so these
// bytes need not be added to the incremental CRC. Stream reads use io.ReadFull.
func (f *fieldReader) readBytes(n uint32) []byte {
	if f.r != nil || f.err != nil || n > uint32(len(f.buf)) {
		f.err = errInvalid
		return nil
	}

	// Restrict capacity so append cannot overwrite the following header fields.
	b := f.buf[:n:n]
	f.buf = f.buf[n:]
	return b
}

var crcTable *[256]uint32

// initCRC allocates the lookup table only when a NUT stream is opened.
// The polynomial is 0x04C11DB7, processed most-significant bit first.
var initCRC = sync.OnceFunc(func() {
	t := new([256]uint32)
	for i := range t {
		c := uint32(i) << 24
		for range 8 {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04c11db7
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	crcTable = t
})

// crcByte updates the non-reflected NUT CRC-32 with one byte. The caller
// must have initialized the shared lookup table with initCRC.
func crcByte(c uint32, b byte) uint32 {
	return c<<8 ^ crcTable[byte(c>>24)^b]
}

// crc continues the CRC over a byte slice. Starting at zero and including
// the stored checksum yields zero for a valid protected NUT header.
func crc(c uint32, b []byte) uint32 {
	for _, v := range b {
		c = crcByte(c, v)
	}
	return c
}
