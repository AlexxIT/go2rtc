package bits

type Writer struct {
	buf  []byte // total buf
	byte *byte  // pointer to current byte
	bits byte   // bits left in byte
}

func NewWriter(buf []byte) *Writer {
	return &Writer{buf: buf}
}

//goland:noinspection GoStandardMethods
func (w *Writer) WriteUint8(b byte) {
	if w.bits != 0 {
		w.WriteBits8(b, 8)
	}

	w.buf = append(w.buf, b)
}

func (w *Writer) WriteBit(b byte) {
	if w.bits == 0 {
		w.buf = append(w.buf, 0)
		w.byte = &w.buf[len(w.buf)-1]
		w.bits = 7
	} else {
		w.bits--
	}

	*w.byte |= (b & 1) << w.bits
}

func (w *Writer) WriteBits(v uint32, n byte) {
	if n == 0 {
		return
	}
	// Finish the current byte, preserving the bits already written.
	if w.bits != 0 {
		k := min(n, w.bits)
		w.bits -= k
		n -= k
		*w.byte |= byte(v>>n&(1<<k-1)) << w.bits
	}

	for n >= 8 {
		n -= 8
		w.buf = append(w.buf, byte(v>>n))
		w.byte = &w.buf[len(w.buf)-1]
	}
	if n != 0 {
		w.bits = 8 - n
		w.buf = append(w.buf, byte(v<<w.bits))
		w.byte = &w.buf[len(w.buf)-1]
	}
}

func (w *Writer) WriteBits16(v uint16, n byte) {
	w.WriteBits(uint32(v), n)
}

func (w *Writer) WriteBits8(v, n byte) {
	w.WriteBits(uint32(v), n)
}

func (w *Writer) WriteAllBits(bit, n byte) {
	v := uint32(0) - uint32(bit&1)
	for n > 32 {
		w.WriteBits(v, 32)
		n -= 32
	}
	w.WriteBits(v, n)
}

func (w *Writer) WriteBool(b bool) {
	if b {
		w.WriteBit(1)
	} else {
		w.WriteBit(0)
	}
}

func (w *Writer) WriteUint16(v uint16) {
	if w.bits != 0 {
		w.WriteBits16(v, 16)
	}

	w.buf = append(w.buf, byte(v>>8), byte(v))
}

func (w *Writer) WriteBytes(bytes ...byte) {
	if w.bits != 0 {
		for _, b := range bytes {
			w.WriteUint8(b)
		}
	}

	w.buf = append(w.buf, bytes...)
}

func (w *Writer) Bytes() []byte {
	return w.buf
}

func (w *Writer) Len() int {
	return len(w.buf)
}

func (w *Writer) Reset() {
	w.buf = w.buf[:0]
	w.bits = 0
}
