package nut

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

// TestMain initializes CRC for tests and benchmarks that construct internal
// readers directly, bypassing NewDemuxer.
func TestMain(m *testing.M) {
	initCRC()
	os.Exit(m.Run())
}

// TestFFmpeg compares demuxing against real NUT output from FFmpeg. It
// covers mixed streams, supported and unexposed codecs, and large frames.
func TestFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip(err)
	}

	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{"multi", []string{"-f", "lavfi", "-i", "testsrc2=size=128x96:rate=25", "-f", "lavfi", "-i", "sine=sample_rate=16000", "-f", "lavfi", "-i", "sine=sample_rate=48000", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", "libx264", "-g", "12", "-c:a:0", "g722", "-c:a:1", "libopus"}},
	}

	for _, c := range []string{"pcm_alaw", "pcm_mulaw", "pcm_s16le", "pcm_s16be", "aac", "libmp3lame", "flac"} {
		cases = append(cases, struct {
			name string
			args []string
		}{c, []string{"-f", "lavfi", "-i", "sine=sample_rate=16000", "-c:a", c}})
	}

	for _, c := range []string{"mjpeg", "rawvideo", "libx265", "libvpx", "libvpx-vp9", "libaom-av1"} {
		cases = append(cases, struct {
			name string
			args []string
		}{c, []string{"-f", "lavfi", "-i", "testsrc2=size=128x96:rate=5", "-c:v", c}})
	}
	cases = append(cases, struct {
		name string
		args []string
	}{"rawvideo-large", []string{"-f", "lavfi", "-i", "testsrc2=size=640x480:rate=5", "-c:v", "rawvideo"}})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-v", "error"}, tc.args...)
			args = append(args, "-t", "2", "-threads", "1", "-f", "nut", "pipe:1")
			b, err := exec.Command(ffmpeg, args...).Output()
			if err != nil {
				if exitErr, ok := err.(*exec.ExitError); ok && strings.Contains(string(exitErr.Stderr), "Unknown encoder") {
					t.Skip(string(exitErr.Stderr))
				}
				t.Fatalf("ffmpeg: %v", err)
			}
			compareProbe(t, ffprobe, b)
		})
	}
}

// compareProbe uses FFprobe as a reference for packet order, stream IDs,
// PTS, keyframe flags and payload hashes, including exact end of input.
func compareProbe(t *testing.T, ffprobe string, b []byte) {
	t.Helper()
	// Hash packet contents instead of comparing container framing or
	// decoded samples; this also detects incorrect elision reconstruction.
	cmd := exec.Command(ffprobe, "-v", "error", "-show_packets", "-show_data_hash", "sha256", "-show_entries", "packet=stream_index,pts,size,flags,data_hash", "-of", "json", "-i", "pipe:0")
	cmd.Stdin = bytes.NewReader(b)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}

	var expected struct {
		Packets []struct {
			StreamIndex int    `json:"stream_index"`
			PTS         int64  `json:"pts"`
			Size        string `json:"size"`
			Flags       string `json:"flags"`
			Hash        string `json:"data_hash"`
		} `json:"packets"`
	}
	if err = json.Unmarshal(out, &expected); err != nil {
		t.Fatal(err)
	}

	d, err := NewDemuxer(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}

	for i, p := range expected.Packets {
		f, err := d.ReadFrame()
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		hash := fmt.Sprintf("SHA256:%x", sha256.Sum256(f.Data))
		size, _ := strconv.Atoi(p.Size)
		if int(f.StreamID) != p.StreamIndex || f.PTS != p.PTS || len(f.Data) != size || !strings.EqualFold(hash, p.Hash) || f.Key != strings.Contains(p.Flags, "K") {
			t.Fatalf("packet %d: stream=%d/%d pts=%d/%d size=%d/%d key=%v/%s hash=%s/%s", i, f.StreamID, p.StreamIndex, f.PTS, p.PTS, len(f.Data), size, f.Key, p.Flags, hash, p.Hash)
		}
	}

	if _, err = d.ReadFrame(); err != io.EOF {
		t.Fatalf("expected EOF: %v", err)
	}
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
