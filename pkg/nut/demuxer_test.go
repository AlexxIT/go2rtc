package nut

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"math/big"
	"os"
	"testing"
	"testing/iotest"
)

// TestMain initializes CRC for tests and benchmarks that construct internal
// readers directly, bypassing NewDemuxer.
func TestMain(m *testing.M) {
	initCRC()
	os.Exit(m.Run())
}

// FuzzDemuxer exercises malformed headers and frames, bounding each input
// to 100 frame reads so fuzzing focuses on parser safety.
func FuzzDemuxer(f *testing.F) {
	f.Add([]byte(fileID))
	if b, err := os.ReadFile("testdata/multi.nut"); err == nil {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		d, err := NewDemuxer(bytes.NewReader(b))
		if err != nil {
			return
		}
		for i := 0; i < 100; i++ {
			if _, err = d.ReadFrame(); err != nil {
				return
			}
		}
	})
}

// TestHeader verifies that stream discovery needs only the initial headers
// and that truncation or header corruption is rejected.
func TestHeader(t *testing.T) {
	b, err := os.ReadFile("testdata/multi.nut")
	if err != nil {
		t.Fatal(err)
	}
	// A one-byte reader prevents bufio from reading past the stream headers.
	rd := bytes.NewReader(b)

	d, err := NewDemuxer(iotest.OneByteReader(rd))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Streams) != 3 {
		t.Fatal(len(d.Streams))
	}
	end := len(b) - rd.Len()
	// All tracks must be available without any media packet or syncpoint.
	if _, err = NewDemuxer(bytes.NewReader(b[:end])); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 4, len(fileID), end - 1} {
		if _, err = NewDemuxer(bytes.NewReader(b[:n])); err == nil {
			t.Fatalf("accepted truncated header at %d", n)
		}
	}

	corrupt := bytes.Clone(b)
	corrupt[len(fileID)+10] ^= 1
	if _, err = NewDemuxer(bytes.NewReader(corrupt)); err == nil {
		t.Fatal("accepted corrupt main header")
	}
}

// TestTimestamp covers integer clock conversion, G.722's RTP clock,
// negative PTS and wraparound at 2^32.
func TestTimestamp(t *testing.T) {
	for _, c := range []struct {
		tb         TimeBase
		pts        int64
		rate, want uint32
	}{
		{TimeBase{1, 16000}, 320, 8000, 160},
		{TimeBase{1, 48000}, 960, 48000, 960},
		{TimeBase{1, 25}, 1, 90000, 3600},
		{TimeBase{1, 90000}, -1, 90000, ^uint32(0)},
		{TimeBase{1, 90000}, 1<<32 + 1, 90000, 1},
	} {
		if got := c.tb.Timestamp(c.pts, c.rate); got != c.want {
			t.Fatalf("%+v: %d", c, got)
		}
	}
}

// TestSyncpoint verifies rational PTS conversion, rounding and rejection
// of timestamps beyond the supported range, including wide products.
func TestSyncpoint(t *testing.T) {
	for _, tc := range []struct {
		base, stream TimeBase
		pts          uint64
		want         int64
		invalid      bool
	}{
		{TimeBase{1, 3}, TimeBase{1, 2}, 5, 3, false},
		{TimeBase{1<<31 - 1, 1<<31 - 2}, TimeBase{1<<31 - 1, 1<<31 - 2}, maxPTS, maxPTS, false},
		{TimeBase{1, 1}, TimeBase{1, 2}, maxPTS, 0, true},
		{TimeBase{1<<31 - 1, 1}, TimeBase{1, 1<<31 - 1}, maxPTS, 0, true},
	} {
		d := Demuxer{bases: []TimeBase{tc.base}, Streams: []Stream{{TimeBase: tc.stream}}}
		// With one time base, global_key_pts equals pts. The last zero
		// is back_ptr, which is not used by the streaming reader.
		b := []byte{byte(tc.pts & 127), 0}
		for v := tc.pts >> 7; v != 0; v >>= 7 {
			b = append([]byte{byte(v&127) | 128}, b...)
		}

		err := d.parseSyncpoint(b)
		if tc.invalid {
			if err != errInvalid {
				t.Fatalf("%+v: %v", tc, err)
			}
		} else if err != nil || d.Streams[0].lastPTS != tc.want {
			t.Fatalf("%+v: pts=%d, err=%v", tc, d.Streams[0].lastPTS, err)
		}
	}
}

// TestFrameCRC exercises the size and PTS thresholds that require a
// frame header CRC, as well as a valid and a corrupted checksum.
func TestFrameCRC(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		size                  uint16
		delta                 int16
		crc, corrupt, invalid bool
	}{
		{"at limits", 20, 5, false, false, false},
		{"large frame", 21, 0, false, false, true},
		{"forward PTS", 1, 6, false, false, true},
		{"backward PTS", 1, -6, false, false, true},
		{"with CRC", 21, 6, true, false, false},
		{"bad CRC", 21, 6, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const code = 1
			d := Demuxer{
				maxDistance: 10,
				Streams:     []Stream{{maxPTSDistance: 5}},
				prefixes:    [][]byte{nil},
			}
			fc := &d.codes[code]
			fc.size = tc.size
			fc.ptsDelta = tc.delta

			var b []byte
			if tc.crc {
				fc.flags = flagCRC
				b = binary.BigEndian.AppendUint32(b, crcByte(0, code))
				if tc.corrupt {
					b[0] ^= 1
				}
			}
			if !tc.invalid {
				b = append(b, make([]byte, tc.size)...)
			}
			d.rd = bufio.NewReader(bytes.NewReader(b))

			f, err := d.readFrame(code)
			if tc.invalid {
				if !errors.Is(err, errInvalid) {
					t.Fatalf("expected invalid frame, got %v", err)
				}
			} else if err != nil || len(f.Data) != int(tc.size) || f.PTS != int64(tc.delta) {
				t.Fatalf("frame=%+v, err=%v", f, err)
			}
		})
	}
}

// TestFrameSizeOverflow ensures the size multiplier cannot bypass the
// frame size limit by overflowing the native integer on a 32-bit host.
func TestFrameSizeOverflow(t *testing.T) {
	const code = 1
	d := Demuxer{
		rd:       bufio.NewReader(bytes.NewReader([]byte{0xa0, 0x80, 0x80, 0})), // size_msb = 64 MiB
		Streams:  []Stream{{}},
		prefixes: [][]byte{nil},
	}
	d.codes[code] = frameCode{flags: flagSize, sizeMul: 65535}

	if _, err := d.readFrame(code); !errors.Is(err, errInvalid) {
		t.Fatalf("expected invalid frame size, got %v", err)
	}
}

// TestTimestampScale checks both timestamp conversion paths against exact
// big.Int arithmetic, including extreme signed timestamps and RTP wrapping.
func TestTimestampScale(t *testing.T) {
	for _, tb := range []TimeBase{{1, 48000}, {1, 8000}, {1, 16000}, {1, 51200}, {1001, 30000}, {1<<31 - 1, 1}, {1<<31 - 1, 1<<31 - 2}} {
		for _, rate := range []uint32{8000, 16000, 48000, 90000, 1<<32 - 1} {
			scale := tb.timestampScale(rate)
			for _, pts := range []int64{0, 1, -1, 1<<32 + 1, -(1<<32 + 1), maxPTS, -maxPTS, math.MaxInt64, math.MinInt64} {
				// The reference computes the full product before truncating
				// the quotient and reducing it modulo the RTP clock width.
				var want big.Int
				want.SetInt64(pts)
				want.Mul(&want, new(big.Int).SetUint64(uint64(tb.Num)*uint64(rate)))
				want.Quo(&want, new(big.Int).SetUint64(uint64(tb.Den)))
				want.Mod(&want, new(big.Int).SetUint64(1<<32))
				if got := scale.timestamp(pts); got != uint32(want.Uint64()) {
					t.Fatalf("scale %+v pts=%d: %d != %s", scale, pts, got, &want)
				}
				if got := tb.Timestamp(pts, rate); got != uint32(want.Uint64()) {
					t.Fatalf("%+v pts=%d rate=%d: %d != %s", tb, pts, rate, got, &want)
				}
			}
		}
	}
}

// TestStreamExtraIndependent ensures that modifying exported codec
// configuration cannot alter the saved header used for repeat validation.
func TestStreamExtraIndependent(t *testing.T) {
	b, err := os.ReadFile("testdata/avc1.nut")
	if err != nil {
		t.Fatal(err)
	}

	d, err := NewDemuxer(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}

	saved := bytes.Clone(d.streamHeaders[0])
	extra := d.Streams[0].Extra
	if len(extra) == 0 {
		t.Fatal("missing codec extra data")
	}
	extra[0] ^= 0xff
	if !bytes.Equal(saved, d.streamHeaders[0]) {
		t.Fatal("Extra aliases saved stream header")
	}
}

// BenchmarkNUTFrame measures the common fixed-size frame path, including
// payload allocation but excluding NUT file and stream header parsing.
func BenchmarkNUTFrame(b *testing.B) {
	data := make([]byte, 160)
	r := bytes.NewReader(data)
	d := Demuxer{rd: bufio.NewReader(r), maxDistance: 1024, Streams: []Stream{{maxPTSDistance: 1000}}, prefixes: [][]byte{nil}}
	d.codes[1] = frameCode{size: 160, ptsDelta: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r.Reset(data)
		d.rd.Reset(r)
		if _, err := d.readFrame(1); err != nil {
			b.Fatal(err)
		}
	}
}

var benchmarkTimestamp uint32

// BenchmarkNUTTimestamp compares the integer, power-of-two denominator
// and general fractional timestamp paths. Ratio setup is outside the timer.
func BenchmarkNUTTimestamp(b *testing.B) {
	for _, c := range []struct {
		name string
		tb   TimeBase
		rate uint32
	}{
		{"integer", TimeBase{1, 48000}, 48000},
		{"power-of-two", TimeBase{1, 51200}, 90000},
		{"fractional", TimeBase{1, 44100}, 48000},
	} {
		b.Run(c.name, func(b *testing.B) {
			scale := c.tb.timestampScale(c.rate)
			var sum uint32
			b.ResetTimer()
			for i := range b.N {
				sum += scale.timestamp(int64(i) * 1024)
			}
			b.StopTimer()
			benchmarkTimestamp = sum
		})
	}
}
