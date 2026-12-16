package bits

import (
	"bytes"
	"testing"
)

func TestReadBits(t *testing.T) {
	data := []byte{0xd3, 0x4a, 0xf1, 0x05, 0x6e, 0x9b, 0x7d, 0xa2, 0x80}
	// Compare with single-bit reads, including truncation and requests wider
	// than the result type. EOF is only set when a read exceeds the input.
	for offset := byte(0); offset < 8; offset++ {
		for n := 0; n <= 255; n++ {
			for _, width := range []int{8, 16, 32, 64} {
				r, ref := NewReader(data), NewReader(data)
				r.ReadBits8(offset)
				ref.ReadBits8(offset)
				var want uint64
				for i := 0; i < n; i++ {
					want = want<<1 | uint64(ref.ReadBit())
				}
				want &= ^uint64(0) >> (64 - width)
				var got uint64
				switch width {
				case 8:
					got = uint64(r.ReadBits8(byte(n)))
				case 16:
					got = uint64(r.ReadBits16(byte(n)))
				case 32:
					got = uint64(r.ReadBits(byte(n)))
				case 64:
					got = r.ReadBits64(byte(n))
				}
				p, b := r.Pos()
				q, c := ref.Pos()
				if got != want || r.EOF != ref.EOF || p != q || b != c || !bytes.Equal(r.Left(), ref.Left()) {
					t.Fatalf("offset=%d n=%d width=%d: %x != %x or reader state differs", offset, n, width, got, want)
				}
				// Check that a subsequent field starts at exactly the same bit.
				if r.ReadBits8(5) != ref.ReadBits8(5) || r.EOF != ref.EOF {
					t.Fatal("subsequent read differs")
				}
			}
		}
	}
}

func TestWriteBits(t *testing.T) {
	for offset := byte(0); offset < 8; offset++ {
		for n := 0; n <= 255; n++ {
			for _, width := range []int{8, 16, 32} {
				w, ref := NewWriter([]byte{0xab}), NewWriter([]byte{0xab})
				w.WriteAllBits(1, offset)
				for i := byte(0); i < offset; i++ {
					ref.WriteBit(1)
				}
				v := uint32(0xa7c35b9d) & (^uint32(0) >> (32 - width))
				switch width {
				case 8:
					w.WriteBits8(byte(v), byte(n))
				case 16:
					w.WriteBits16(uint16(v), byte(n))
				case 32:
					w.WriteBits(v, byte(n))
				}
				for i := n - 1; i >= 0; i-- {
					ref.WriteBit(byte(v >> i))
				}
				w.WriteBit(1)
				ref.WriteBit(1)
				if !bytes.Equal(w.Bytes(), ref.Bytes()) {
					t.Fatalf("offset=%d n=%d width=%d: %x != %x", offset, n, width, w.Bytes(), ref.Bytes())
				}
			}
		}
	}
}

func TestWriteAllBits(t *testing.T) {
	for offset := byte(0); offset < 8; offset++ {
		for n := 0; n <= 255; n++ {
			for _, bit := range []byte{0, 1, 2, 255} {
				w, ref := NewWriter(nil), NewWriter(nil)
				for i := byte(0); i < offset; i++ {
					w.WriteBit(1)
					ref.WriteBit(1)
				}
				w.WriteAllBits(bit, byte(n))
				for i := 0; i < n; i++ {
					ref.WriteBit(bit)
				}
				w.WriteBits8(3, 2)
				ref.WriteBit(1)
				ref.WriteBit(1)
				if !bytes.Equal(w.Bytes(), ref.Bytes()) {
					t.Fatalf("offset=%d n=%d bit=%d: %x != %x", offset, n, bit, w.Bytes(), ref.Bytes())
				}
			}
		}
	}
}

func FuzzBitFields(f *testing.F) {
	f.Add([]byte{1, 3, 8, 13, 16, 24, 32, 0}, uint32(0xa7c35b9d))
	f.Fuzz(func(t *testing.T, fields []byte, seed uint32) {
		if len(fields) > 1024 {
			return
		}
		w, ref := NewWriter(nil), NewWriter(nil)
		for _, n := range fields {
			seed = seed*1664525 + 1013904223
			w.WriteBits(seed, n)
			for i := int(n) - 1; i >= 0; i-- {
				ref.WriteBit(byte(seed >> i))
			}
		}
		if !bytes.Equal(w.Bytes(), ref.Bytes()) {
			t.Fatal("writer differs from single-bit reference")
		}
		r, rr := NewReader(w.Bytes()), NewReader(w.Bytes())
		for _, n := range fields {
			var want uint32
			for i := 0; i < int(n); i++ {
				want = want<<1 | uint32(rr.ReadBit())
			}
			if r.ReadBits(n) != want || r.EOF != rr.EOF {
				t.Fatal("reader differs from single-bit reference")
			}
		}
	})
}

func BenchmarkReadFields(b *testing.B) {
	data := bytes.Repeat([]byte{0xa7, 0x35, 0x9d, 0xc3}, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r := NewReader(data)
		for range 16 {
			r.ReadBit()
			r.ReadBits8(3)
			r.ReadBits8(5)
			r.ReadBits8(8)
			r.ReadBits16(13)
			r.ReadBits16(16)
			r.ReadBits(24)
			r.ReadBits(32)
		}
	}
}

func BenchmarkWriteFields(b *testing.B) {
	w := NewWriter(make([]byte, 0, 256))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w.Reset()
		for range 16 {
			w.WriteBit(1)
			w.WriteBits8(7, 3)
			w.WriteBits8(19, 5)
			w.WriteBits8(211, 8)
			w.WriteBits16(1234, 13)
			w.WriteBits16(0xabcd, 16)
			w.WriteBits(0xabcdef, 24)
			w.WriteBits(0x12345678, 32)
		}
	}
}
