package opus

import (
	"encoding/hex"
	"testing"
)

func TestRangeDecoder(t *testing.T) {
	// Generated with an independent encoder interval model (RFC 6716 section
	// 5.1), choosing an interior point of the final interval and appending raw
	// bits. No production decoder or encoder is used to construct the vector.
	data, err := hex.DecodeString("ade4ce955880510052e6f78935")
	if err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(data)

	check := func(value, want uint32, rng uint32, frac int) {
		t.Helper()
		if value != want || d.rng != rng || d.tellFrac() != frac || d.tell() != (frac+7)/8 || d.failed {
			t.Fatalf("value=%d want=%d, range=%08x want=%08x, bits=%d frac=%d want=%d, failed=%v",
				value, want, d.rng, rng, d.tell(), d.tellFrac(), frac, d.failed)
		}
	}

	check(0, 0, 0x80000000, 8)

	// Non-uniform and uniform symbols, including the first-symbol remainder.
	v := d.decode(7)
	if v >= 5 {
		t.Fatalf("frequency %d outside [0,5)", v)
	}
	d.update(0, 5, 7)
	check(0, 0, 0x5b6db6dc, 12)
	check(d.decodeUint(3), 2, 0x1e79e79e, 25)

	if d.decodeBit(3) {
		t.Fatal("expected zero")
	}
	check(0, 0, 0x1aaaaaab, 27)
	if !d.decodeBit(4) {
		t.Fatal("expected one")
	}
	check(0, 0, 0x01aaaaaa, 59)

	check(uint32(d.decodeICDF([]uint8{200, 100, 0}, 8)), 1, 0x00a6aa68, 69)
	check(uint32(d.decodeICDF([]uint8{12, 4, 0}, 4)), 2, 0x29aa9800, 85)

	// Raw bits cross byte boundaries and may be interleaved with range symbols.
	check(d.rawBits(5), 21, 0x29aa9800, 125)
	check(d.decodeUint(256), 222, 0x29aa9800, 189)
	check(d.decodeUint(1000), 777, 0x2aaa9700, 269)
	check(d.decodeUint(1), 0, 0x2aaa9700, 269)
	check(d.decodeUint(^uint32(0)), 0xABCDEF12, 0x2aaa9700, 525)
	check(d.rawBits(8), 0xA5, 0x2aaa9700, 589)
}

func TestRangeDecoderZeroPadding(t *testing.T) {
	for _, data := range [][]byte{nil, {0}, {0, 0, 0, 0}} {
		d := newRangeDecoder(data)
		for i := 0; i < 10; i++ {
			if v := d.decodeUint(256); v != 0 {
				t.Fatalf("got %d, want zero", v)
			}
		}
		if d.failed || d.tell() != 81 || d.tellFrac() != 648 {
			t.Fatalf("unexpected state: %+v", d)
		}
	}
}

func TestRangeDecoderRawOverlap(t *testing.T) {
	// The initial range lookahead reads this entire byte, including raw bits.
	d := newRangeDecoder([]byte{0xA5})
	if !d.decodeBit(1) || d.rawBits(6) != 0x25 || d.failed || d.tell() != 8 {
		t.Fatalf("unexpected state: %+v", d)
	}
	if v := d.rawBits(2); v != 2 || d.failed {
		t.Fatalf("raw bits=%d, state=%+v", v, d)
	}
	if v := d.rawBits(1); v != 0 || !d.failed {
		t.Fatalf("expected raw bit underflow: %d, %+v", v, d)
	}
}

func TestRangeDecoderRaw32(t *testing.T) {
	d := newRangeDecoder([]byte{0x12, 0x34, 0x56, 0x78})
	if d.rawBits(0) != 0 || d.tell() != 1 {
		t.Fatal("zero bits changed state")
	}
	if v := d.rawBits(32); v != 0x12345678 || d.failed {
		t.Fatalf("raw bits=%08x, state=%+v", v, d)
	}
}

func TestRangeDecoderInvalidUint(t *testing.T) {
	d := newRangeDecoder([]byte{0xFF, 0xFF, 0xFF, 0xFF})
	if v := d.decodeUint(257); v != 256 || !d.failed {
		t.Fatalf("expected invalid integer to be clamped: %d, %+v", v, d)
	}
}

func FuzzRangeDecoder(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xFF})
	f.Add([]byte{0xAD, 0xE4, 0xCE, 0x95})
	f.Fuzz(func(t *testing.T, data []byte) {
		d := newRangeDecoder(data)
		prev := d.tellFrac()
		for i := 0; i < 32; i++ {
			d.decodeBit(uint(i%23 + 1))
			d.decodeICDF([]uint8{200, 100, 0}, 8)
			if v := d.decodeUint(1000); v >= 1000 {
				t.Fatalf("integer out of bounds: %d", v)
			}
			d.rawBits(i % 25)
			if d.rng <= 1<<23 || d.rng > 1<<31 || d.val >= d.rng {
				t.Fatalf("invalid range state: %+v", d)
			}
			frac := d.tellFrac()
			if frac < prev || d.tell() != (frac+7)/8 {
				t.Fatalf("invalid bit usage: %d -> %d, tell=%d", prev, frac, d.tell())
			}
			prev = frac
		}
	})
}
