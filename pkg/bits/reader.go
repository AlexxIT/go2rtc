package bits

type Reader struct {
	EOF bool // if end of buffer raised during reading

	buf  []byte // total buf
	byte byte   // current byte
	bits byte   // bits left in byte
	pos  int    // current pos in buf
}

func NewReader(b []byte) *Reader {
	return &Reader{buf: b}
}

//goland:noinspection GoStandardMethods
func (r *Reader) ReadUint8() byte {
	if r.bits != 0 {
		return r.ReadBits8(8)
	}

	if r.pos >= len(r.buf) {
		r.EOF = true
		return 0
	}

	b := r.buf[r.pos]
	r.pos++
	return b
}

func (r *Reader) ReadUint16() uint16 {
	if r.bits != 0 {
		return r.ReadBits16(16)
	}
	return uint16(r.ReadUint8())<<8 | uint16(r.ReadUint8())
}

func (r *Reader) ReadUint24() uint32 {
	if r.bits != 0 {
		return r.ReadBits(24)
	}
	return uint32(r.ReadUint8())<<16 | uint32(r.ReadUint8())<<8 | uint32(r.ReadUint8())
}

func (r *Reader) ReadUint32() uint32 {
	if r.bits != 0 {
		return r.ReadBits(32)
	}
	return uint32(r.ReadUint8())<<24 | uint32(r.ReadUint8())<<16 | uint32(r.ReadUint8())<<8 | uint32(r.ReadUint8())
}

func (r *Reader) ReadBit() byte {
	if r.bits == 0 {
		r.byte = r.ReadUint8()
		r.bits = 7
	} else {
		r.bits--
	}

	return (r.byte >> r.bits) & 0b1
}

func (r *Reader) ReadBits(n byte) (res uint32) {
	// Consume the remaining bits of the current byte first.
	if r.bits != 0 {
		k := min(n, r.bits)
		r.bits -= k
		n -= k
		res = uint32(r.byte>>r.bits) & (1<<k - 1)
	}

	// Read whole bytes without calling ReadBit for every bit.
	for n >= 8 {
		r.byte = r.ReadUint8()
		res = res<<8 | uint32(r.byte)
		n -= 8
	}
	if n != 0 {
		r.byte = r.ReadUint8()
		r.bits = 8 - n
		res = res<<n | uint32(r.byte>>r.bits)
	}
	return
}

func (r *Reader) ReadBits8(n byte) uint8 {
	return uint8(r.ReadBits(n))
}

func (r *Reader) ReadBits16(n byte) uint16 {
	return uint16(r.ReadBits(n))
}

func (r *Reader) ReadBits64(n byte) uint64 {
	if n <= 32 {
		return uint64(r.ReadBits(n))
	}
	hi := r.ReadBits(n - 32)
	return uint64(hi)<<32 | uint64(r.ReadBits(32))
}

func (r *Reader) ReadFloat32() float64 {
	i := r.ReadUint16()
	f := r.ReadUint16()
	return float64(i) + float64(f)/65536
}

func (r *Reader) ReadBytes(n int) (b []byte) {
	if r.bits == 0 {
		if r.pos+n > len(r.buf) {
			r.EOF = true
			return nil
		}

		b = r.buf[r.pos : r.pos+n]
		r.pos += n
	} else {
		b = make([]byte, n)
		for i := range n {
			b[i] = r.ReadUint8()
		}
	}

	return
}

// ReadUEGolomb - ReadExponentialGolomb (unsigned)
func (r *Reader) ReadUEGolomb() uint32 {
	var size byte
	for size = 0; size < 32; size++ {
		if b := r.ReadBit(); b != 0 || r.EOF {
			break
		}
	}
	return r.ReadBits(size) + (1 << size) - 1
}

// ReadSEGolomb - ReadSignedExponentialGolomb
func (r *Reader) ReadSEGolomb() int32 {
	if b := r.ReadUEGolomb(); b%2 == 0 {
		return -int32(b / 2)
	} else {
		return int32((b + 1) / 2)
	}
}

func (r *Reader) Left() []byte {
	return r.buf[r.pos:]
}

func (r *Reader) Pos() (int, byte) {
	return r.pos - 1, r.bits
}
