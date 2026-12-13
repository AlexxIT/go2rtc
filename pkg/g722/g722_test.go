package g722

import (
	"bytes"
	"encoding/binary"
	"os"
	"slices"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readPCM(t *testing.T, name string) []int16 {
	t.Helper()
	b := readFixture(t, name)
	if len(b)%2 != 0 {
		t.Fatal("odd PCM fixture length")
	}

	pcm := make([]int16, len(b)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return pcm
}

func equalPCM(t *testing.T, got, want []int16) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("length: got %d, want %d", len(got), len(want))
	}
	for i, v := range got {
		if v != want[i] {
			t.Fatalf("sample %d: got %d, want %d", i, v, want[i])
		}
	}
}

func TestEncoderFFmpeg(t *testing.T) {
	src := readPCM(t, "input.pcm")
	want := readFixture(t, "encoded.g722")
	got := make([]byte, len(src)/2)

	var e Encoder
	if n := e.Encode(got, src); n != len(want) || !bytes.Equal(got, want) {
		t.Fatal("encoder differs from FFmpeg")
	}

	// Calls of varying lengths must produce exactly the same stream.
	e.Reset()

	for i := 0; i < len(got); {
		n := min(1+i%193, len(got)-i)
		if e.Encode(got[i:i+n], src[2*i:2*(i+n)]) != n {
			t.Fatal("wrong encoded length")
		}
		i += n
	}

	if !bytes.Equal(got, want) {
		t.Fatal("chunked encoder differs from FFmpeg")
	}
}

func TestDecoderFFmpeg(t *testing.T) {
	for _, tc := range []struct{ encoded, pcm string }{
		{"encoded.g722", "decoded.pcm"},
		{"random.g722", "random.pcm"},
	} {
		t.Run(tc.encoded, func(t *testing.T) {
			src := readFixture(t, tc.encoded)
			want := readPCM(t, tc.pcm)
			got := make([]int16, len(src)*2)

			var d Decoder
			if d.Decode(got, src) != len(want) {
				t.Fatal("wrong decoded length")
			}
			equalPCM(t, got, want)

			d.Reset()

			for i := 0; i < len(src); {
				n := min(1+i%211, len(src)-i)
				if d.Decode(got[2*i:2*(i+n)], src[i:i+n]) != 2*n {
					t.Fatal("wrong decoded length")
				}
				i += n
			}

			equalPCM(t, got, want)
		})
	}
}

func TestBufferContract(t *testing.T) {
	var e Encoder
	var d Decoder
	var enc [4]byte
	var dec [8]int16

	// Initialize codec state.
	e.Encode(enc[:], []int16{1, 2, 3, 4})
	d.Decode(dec[:], enc[:2])

	e0, d0 := e, d
	enc0, dec0 := enc, dec

	// Empty input.
	if e.Encode(nil, nil) != 0 || d.Decode(nil, nil) != 0 {
		t.Fatal("empty input must return zero")
	}

	// Insufficient output buffer.
	if e.Encode(enc[:1], []int16{1, 2, 3, 4}) != 0 {
		t.Fatal("short encoded buffer must return zero")
	}
	if d.Decode(dec[:3], enc[:2]) != 0 {
		t.Fatal("short PCM buffer must return zero")
	}

	// Incomplete PCM sample pair.
	if e.Encode(enc[:], []int16{1}) != 0 {
		t.Fatal("odd PCM length must return zero")
	}
	if e.Encode(enc[:], []int16{1, 2, 3}) != 0 {
		t.Fatal("odd PCM length must return zero")
	}

	// Missing output buffer.
	if e.Encode(nil, []int16{1, 2}) != 0 {
		t.Fatal("nil encoded buffer must return zero")
	}
	if d.Decode(nil, enc[:2]) != 0 {
		t.Fatal("nil PCM buffer must return zero")
	}

	// Invalid calls must not modify codec state or output buffers.
	if e != e0 || d != d0 {
		t.Fatal("invalid or empty input changed state")
	}
	if enc != enc0 || dec != dec0 {
		t.Fatal("invalid or empty input changed output")
	}

	// Valid calls must not modify unused output space.
	enc = [4]byte{0, 0, 0xAA, 0xBB}
	dec = [8]int16{0, 0, 0, 0, -1234, 1234, -1234, 1234}

	if e.Encode(enc[:], []int16{1, 2, 3, 4}) != 2 {
		t.Fatal("wrong encoded length")
	}
	if d.Decode(dec[:], enc[:2]) != 4 {
		t.Fatal("wrong decoded length")
	}

	if enc[2] != 0xAA || enc[3] != 0xBB {
		t.Fatal("encoded output tail changed")
	}
	if dec[4] != -1234 || dec[5] != 1234 ||
		dec[6] != -1234 || dec[7] != 1234 {
		t.Fatal("PCM output tail changed")
	}

	// Reset must restore the zero value.
	e.Reset()
	d.Reset()

	if e != (Encoder{}) || d != (Decoder{}) {
		t.Fatal("reset did not clear state")
	}
}

func TestAllocs(t *testing.T) {
	var e Encoder
	var d Decoder
	var src, dst [320]int16
	var encoded [160]byte

	if n := testing.AllocsPerRun(100, func() {
		e.Encode(encoded[:], src[:])
		d.Decode(dst[:], encoded[:])
	}); n != 0 {
		t.Fatalf("allocations per encode/decode: %g", n)
	}
}

func FuzzDecoder(f *testing.F) {
	f.Add([]byte{0, 255, 0x55, 0xAA})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 16384 {
			t.Skip()
		}

		var a, b Decoder
		got, want := make([]int16, len(src)*2), make([]int16, len(src)*2)

		a.Decode(want, src)

		for i := range src {
			b.Decode(got[2*i:2*i+2], src[i:i+1])
		}

		if !slices.Equal(got, want) {
			t.Fatal("chunk boundary changed decoded data")
		}
	})
}

func FuzzEncoder(f *testing.F) {
	f.Add([]byte{0, 255, 0x55, 0xAA, 0, 0, 1, 0})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 32768 {
			t.Skip()
		}

		src := make([]int16, len(data)/4*2)
		for i := range src {
			src[i] = int16(binary.LittleEndian.Uint16(data[2*i:]))
		}

		var a, b Encoder
		got, want := make([]byte, len(src)/2), make([]byte, len(src)/2)

		a.Encode(want, src)

		for i := range got {
			b.Encode(got[i:i+1], src[2*i:2*i+2])
		}

		if !bytes.Equal(got, want) {
			t.Fatal("chunk boundary changed encoded data")
		}
	})
}
