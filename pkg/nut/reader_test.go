package nut

import (
	"bufio"
	"bytes"
	"io"
	"math"
	"testing"
)

// TestFieldReaderBounds covers valid endpoints and overflow for the
// unsigned field limits and signed 16-bit NUT encoding.
func TestFieldReaderBounds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		data    []byte
		read    func(*fieldReader) int64
		want    int64
		invalid bool
	}{
		{"uint8 max", []byte{0x81, 0x7f}, func(f *fieldReader) int64 { return int64(f.readUint32(255)) }, 255, false},
		{"uint8 overflow", []byte{0x82, 0}, func(f *fieldReader) int64 { return int64(f.readUint32(255)) }, 0, true},
		{"uint8 limit", []byte{4}, func(f *fieldReader) int64 { return int64(f.readUint32(3)) }, 0, true},
		{"uint16 max", []byte{0x83, 0xff, 0x7f}, func(f *fieldReader) int64 { return int64(f.readUint32(65535)) }, 65535, false},
		{"uint16 overflow", []byte{0x84, 0x80, 0}, func(f *fieldReader) int64 { return int64(f.readUint32(65535)) }, 0, true},
		{"uint32 max", []byte{0x8f, 0xff, 0xff, 0xff, 0x7f}, func(f *fieldReader) int64 { return int64(f.readUint32(0xffffffff)) }, 0xffffffff, false},
		{"uint32 overflow", []byte{0x90, 0x80, 0x80, 0x80, 0}, func(f *fieldReader) int64 { return int64(f.readUint32(0xffffffff)) }, 0, true},
		{"int16 max", []byte{0x83, 0xff, 0x7d}, func(f *fieldReader) int64 { return int64(f.readInt16()) }, 32767, false},
		{"int16 min", []byte{0x84, 0x80, 0}, func(f *fieldReader) int64 { return int64(f.readInt16()) }, -32768, false},
		{"int16 overflow", []byte{0x83, 0xff, 0x7f}, func(f *fieldReader) int64 { return int64(f.readInt16()) }, 0, true},
		{"int16 underflow", []byte{0x84, 0x80, 2}, func(f *fieldReader) int64 { return int64(f.readInt16()) }, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fieldReader{buf: tc.data}
			if got := tc.read(&f); got != tc.want || (f.err != nil) != tc.invalid {
				t.Fatalf("value=%d, err=%v", got, f.err)
			}
		})
	}
}

// TestUint32Reader compares the narrow decoder with the 64-bit decoder
// for range checks, leading zero groups, truncation and CRC accounting.
func TestUint32Reader(t *testing.T) {
	for _, b := range [][]byte{
		{0}, {127}, {0x81, 0}, {0x8f, 0xff, 0xff, 0xff, 0x7f},
		{0x90, 0x80, 0x80, 0x80, 0},
		{0x80, 0x80, 0x80, 0x80, 0x80, 0x8f, 0xff, 0xff, 0xff, 0x7f},
		{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0},
		{0x80},
	} {
		for _, max := range []uint32{0, 3, 127, 255, 256, 65535, 1 << 26, 1<<32 - 1} {
			wide := fieldReader{buf: b}
			want := wide.readUint64(uint64(max))
			narrow := fieldReader{buf: b}
			got := narrow.readUint32(max)

			if uint64(got) != want || (wide.err != nil) != (narrow.err != nil) {
				t.Fatalf("%x max=%d: %d %v != %d %v", b, max, got, narrow.err, want, wide.err)
			}
			if narrow.err == nil && narrow.crc != wide.crc {
				t.Fatalf("%x: CRC mismatch", b)
			}
		}
	}
}

// TestUint64Reader checks ten-byte encodings at the uint64 boundary and
// values above a caller-provided maximum.
func TestUint64Reader(t *testing.T) {
	for _, tc := range []struct {
		data      []byte
		max, want uint64
		invalid   bool
	}{
		{[]byte{0x81, 0}, 128, 128, false},
		{[]byte{0x81, 0}, 127, 0, true},
		{[]byte{0x81, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}, math.MaxUint64, math.MaxUint64, false},
		{[]byte{0x81, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}, math.MaxUint64 - 1, 0, true},
		{[]byte{0x82, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0}, math.MaxUint64, 0, true},
	} {
		f := fieldReader{buf: tc.data}
		if got := f.readUint64(tc.max); got != tc.want || (f.err != nil) != tc.invalid {
			t.Fatalf("%x max=%d: value=%d, err=%v", tc.data, tc.max, got, f.err)
		}
	}
}

// TestReadBytesBounds checks the remaining-buffer limit, including lengths
// that would become negative if converted to a 32-bit signed int.
func TestReadBytesBounds(t *testing.T) {
	for _, n := range []uint32{0, 1, 2, 1 << 31, 1<<32 - 1} {
		f := fieldReader{buf: []byte{1}}
		b := f.readBytes(n)
		if n <= 1 {
			if f.err != nil || uint32(len(b)) != n {
				t.Fatalf("size=%d: %x, %v", n, b, f.err)
			}
		} else if f.err == nil || b != nil {
			t.Fatalf("accepted size %d", n)
		}
	}
}

// TestFieldReaderSources verifies identical integer decoding, truncation
// errors and CRC accumulation for slice-backed and stream-backed readers.
func TestFieldReaderSources(t *testing.T) {
	data := []byte{0x81, 0, 0x82, 0, 0x80}
	for _, f := range []fieldReader{
		{buf: data},
		{r: bufio.NewReader(bytes.NewReader(data))},
	} {
		if v := f.readUint32(256); v != 128 || f.err != nil {
			t.Fatalf("uint32: %d, %v", v, f.err)
		}
		if v := f.readUint64(256); v != 256 || f.err != nil {
			t.Fatalf("uint64: %d, %v", v, f.err)
		}
		if v := f.readUint32(256); v != 0 || f.err != io.EOF {
			t.Fatalf("truncated: %d, %v", v, f.err)
		}
		if f.crc != crc(0, data) {
			t.Fatal("CRC mismatch")
		}
	}
}

// TestFieldReaderBytes verifies zero-copy extraction with bounded capacity
// and rejection of reads beyond the remaining header.
func TestFieldReaderBytes(t *testing.T) {
	data := []byte{1, 2, 3}
	f := fieldReader{buf: data}
	b := f.readBytes(2)
	if !bytes.Equal(b, []byte{1, 2}) || !bytes.Equal(f.buf, []byte{3}) || f.err != nil {
		t.Fatalf("bytes=%v, rest=%v, err=%v", b, f.buf, f.err)
	}
	if cap(b) != len(b) || &b[0] != &data[0] {
		t.Fatal("readBytes must return a bounded view")
	}
	if b = f.readBytes(2); b != nil || f.err != errInvalid {
		t.Fatalf("truncated bytes=%v, err=%v", b, f.err)
	}
}

// TestSkipUint compares skipping with full uint64 decoding, including
// malformed encodings, CRC state and the position of the next field.
func TestSkipUint(t *testing.T) {
	for _, data := range [][]byte{
		{0, 42}, {127, 42}, {0x81, 0, 42},
		{0x81, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 42},
		{0x82, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0},
		{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0},
		{0x80}, nil,
	} {
		for _, stream := range []bool{false, true} {
			a, b := fieldReader{buf: data}, fieldReader{buf: data}
			if stream {
				a = fieldReader{r: bufio.NewReader(bytes.NewReader(data))}
				b = fieldReader{r: bufio.NewReader(bytes.NewReader(data))}
			}

			a.readUint64(math.MaxUint64)
			b.skipUint()
			if a.err != b.err || a.crc != b.crc {
				t.Fatalf("%x stream=%v: skip=%v/%x read=%v/%x", data, stream, b.err, b.crc, a.err, a.crc)
			}
			if a.err == nil && a.readUint32(42) != b.readUint32(42) {
				t.Fatal("skipUint consumed the following field")
			}
		}
	}
}

// BenchmarkNUTUint32 measures decoding a three-byte varint from a header
// slice, including CRC accumulation.
func BenchmarkNUTUint32(b *testing.B) {
	data := []byte{0x81, 0x82, 0x03}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		f := fieldReader{buf: data}
		f.readUint32(1 << 24)
	}
}
