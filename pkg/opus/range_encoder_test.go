package opus

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"testing"
)

func TestRangeEncoder(t *testing.T) {
	// The expected bytes were calculated with an independent arbitrary-precision
	// interval model, selecting the shortest binary prefix inside the final range.
	// The symbols are the same as in TestRangeDecoder.
	for _, fixture := range []string{"ade4ce954052e6f78935", "ade4ce9540000052e6f78935"} {
		want, err := hex.DecodeString(fixture)
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte{0xFF}, len(want))
		e := newRangeEncoder(data)
		check := func(rng uint32, frac int) {
			t.Helper()
			if e.rng != rng || e.tellFrac() != frac || e.tell() != (frac+7)/8 || e.failed {
				t.Fatalf("range=%08x want=%08x, bits=%d frac=%d want=%d, failed=%v",
					e.rng, rng, e.tell(), e.tellFrac(), frac, e.failed)
			}
		}

		check(0x80000000, 8)
		e.encode(0, 5, 7)
		check(0x5b6db6dc, 12)
		e.encodeUint(2, 3)
		check(0x1e79e79e, 25)
		e.encodeBit(false, 3)
		check(0x1aaaaaab, 27)
		e.encodeBit(true, 4)
		check(0x01aaaaaa, 59)
		e.encodeICDF(1, []uint8{200, 100, 0}, 8)
		check(0x00a6aa68, 69)
		e.encodeICDF(2, []uint8{12, 4, 0}, 4)
		check(0x29aa9800, 85)
		e.rawBits(21, 5)
		check(0x29aa9800, 125)
		e.encodeUint(222, 256)
		check(0x29aa9800, 189)
		e.encodeUint(777, 1000)
		check(0x2aaa9700, 269)
		e.encodeUint(0, 1)
		check(0x2aaa9700, 269)
		e.encodeUint(0xABCDEF12, ^uint32(0))
		check(0x2aaa9700, 525)
		e.rawBits(0xA5, 8)
		check(0x2aaa9700, 589)

		if err = e.finish(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, want) {
			t.Fatalf("got %x, want %x", data, want)
		}
	}
}

func TestRangeEncoderCarry(t *testing.T) {
	// Exercise both outcomes of a delayed carry through consecutive 0xFF bytes.
	for _, tc := range []struct {
		carry uint32
		want  []byte
	}{
		{0x56, []byte{0x12, 0xFF, 0xFF, 0x56}},
		{0x156, []byte{0x13, 0, 0, 0x56}},
	} {
		data := make([]byte, 4)
		e := newRangeEncoder(data)
		e.carryOut(0x12)
		e.carryOut(0xFF)
		e.carryOut(0xFF)
		if e.pos != 0 {
			t.Fatal("premature output")
		}
		e.carryOut(tc.carry)
		e.carryOut(0)
		if e.failed || !bytes.Equal(data, tc.want) {
			t.Fatalf("got %x, want %x", data, tc.want)
		}
	}
}

func TestRangeEncoderRawOverlap(t *testing.T) {
	data := []byte{0xFF}
	e := newRangeEncoder(data)
	e.encodeBit(true, 1)
	e.rawBits(0x25, 6)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	if data[0] != 0xA5 {
		t.Fatalf("got %x, want a5", data)
	}
	d := newRangeDecoder(data)
	if !d.decodeBit(1) || d.rawBits(6) != 0x25 || d.failed {
		t.Fatalf("unexpected decoder state: %+v", d)
	}
}

func TestRangeEncoderRaw32(t *testing.T) {
	data := bytes.Repeat([]byte{0xFF}, 5)
	e := newRangeEncoder(data)
	e.rawBits(0, 0)
	e.rawBits(0x12345678, 32)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte{0, 0x12, 0x34, 0x56, 0x78}) {
		t.Fatalf("unexpected data: %x", data)
	}
}

func TestRangeEncoderOverflow(t *testing.T) {
	for _, tc := range []struct {
		size   int
		encode func(*rangeEncoder)
	}{
		{0, func(e *rangeEncoder) { e.rawBits(1, 1) }},
		{0, func(e *rangeEncoder) { e.encodeBit(true, 1) }},
		{1, func(e *rangeEncoder) { e.rawBits(0, 16) }},
		{1, func(e *rangeEncoder) { e.encodeUint(255, 256); e.encodeBit(true, 1) }},
		{1, func(e *rangeEncoder) { e.encodeUint(3, 4); e.rawBits(127, 7) }},
		{1, func(e *rangeEncoder) { e.rawBits(0xFF, 8); e.encodeBit(true, 1) }},
	} {
		e := newRangeEncoder(make([]byte, tc.size))
		tc.encode(&e)
		if err := e.finish(); err == nil {
			t.Fatalf("expected overflow: %+v", e)
		}
	}
}

// rangeRoundTrip encodes and decodes the same operations, comparing the bit
// budget and range after each operation, not just the decoded values.
func rangeRoundTrip(t *testing.T, data []byte) {
	t.Helper()
	if len(data) > 1024 {
		data = data[:1024]
	}
	type state struct {
		rng  uint32
		frac int
	}
	states := make([]state, len(data))
	encode := func(e *rangeEncoder) {
		for i, b := range data {
			v := uint32(b)
			switch b % 5 {
			case 0:
				e.encodeBit(b&8 != 0, uint(b%23+1))
			case 1:
				e.encodeICDF(int(b%3), []uint8{200, 100, 0}, 8)
			case 2:
				e.encodeUint(v*0x01010101, ^uint32(0))
			case 3:
				e.rawBits(v&(1<<(b%9)-1), int(b%9))
			case 4:
				e.encode(v%7, v%7+1, 7)
			}
			states[i] = state{e.rng, e.tellFrac()}
		}
	}

	// First measure the budget, then encode with no spare bytes. This also
	// exercises the overlap between the final range byte and raw bits.
	e := newRangeEncoder(make([]byte, len(data)*5+1))
	encode(&e)
	buf := bytes.Repeat([]byte{0xFF}, (e.tell()+7)/8)
	e = newRangeEncoder(buf)
	encode(&e)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}
	d := newRangeDecoder(buf)
	for i, b := range data {
		v := uint32(b)
		var got, want uint32
		switch b % 5 {
		case 0:
			if d.decodeBit(uint(b%23+1)) != (b&8 != 0) {
				t.Fatalf("bit mismatch at %d", i)
			}
		case 1:
			got, want = uint32(d.decodeICDF([]uint8{200, 100, 0}, 8)), v%3
		case 2:
			got, want = d.decodeUint(^uint32(0)), v*0x01010101
		case 3:
			got, want = d.rawBits(int(b%9)), v&(1<<(b%9)-1)
		case 4:
			got, want = d.decode(7), v%7
			d.update(want, want+1, 7)
		}
		if got != want || d.failed || d.rng != states[i].rng || d.tellFrac() != states[i].frac {
			t.Fatalf("step %d: got=%d want=%d, range=%08x, frac=%d, want state=%+v", i, got, want, d.rng, d.tellFrac(), states[i])
		}
	}
}

func TestRangeEncoderRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for n := 0; n < 128; n++ {
		data := make([]byte, n)
		r.Read(data)
		rangeRoundTrip(t, data)
	}
}

func FuzzRangeEncoder(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 1, 2, 3, 4, 255})
	f.Fuzz(rangeRoundTrip)
}
