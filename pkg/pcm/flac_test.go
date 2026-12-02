package pcm

import (
	"encoding/hex"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestFLACFrameBufferSize(t *testing.T) {
	for _, codec := range []string{core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML} {
		width := 1
		if codec == core.CodecPCM || codec == core.CodecPCML {
			width = 2
		}
		var got []uint32
		h := FLACEncoder(codec, 16000, func(p *rtp.Packet) {
			got = append(got, FLACFrameSamples(p.Payload))
			if len(p.Payload) < int(got[len(got)-1])*2 {
				t.Fatal("short frame")
			}
		})
		for _, n := range []int{0, 32760, 32768, 32769, 65536} {
			h(&rtp.Packet{Payload: make([]byte, n*width)})
		}
		if width == 2 {
			h(&rtp.Packet{Payload: []byte{1, 2, 3}})
		}
		if !slices.Equal(got, []uint32{32760, 32768}) {
			t.Fatalf("%s: %v", codec, got)
		}
	}
}

func TestWriteFLACNumber(t *testing.T) {
	for _, tc := range []struct {
		number uint64
		want   string
	}{
		{0, "00"},
		{0x7f, "7f"},
		{0x80, "c280"},
		{0x7ff, "dfbf"},
		{0x800, "e0a080"},
		{0xd800, "eda080"},
		{0xffff, "efbfbf"},
		{0x10000, "f0908080"},
		{0x110000, "f4908080"},
		{0x1fffff, "f7bfbfbf"},
		{0x200000, "f888808080"},
		{0x3ffffff, "fbbfbfbfbf"},
		{0x4000000, "fc8480808080"},
		{0x7fffffff, "fdbfbfbfbfbf"},
		{0x80000000, "fe828080808080"},
		{0xfffffffff, "febfbfbfbfbfbf"},
		{0x1000000000, "00"}, // 36-bit wraparound
	} {
		var b [7]byte
		n := writeFLACNumber(b[:], tc.number)
		if got := hex.EncodeToString(b[:n]); got != tc.want {
			t.Fatalf("%x: got %s, want %s", tc.number, got, tc.want)
		}

		// Verify the block size remains readable after any number length.
		frame := append([]byte{0xff, 0xf9, 0x74, 0x08}, b[:n]...)
		frame = append(frame, 0x01, 0x3f) // 320 samples - 1
		if got := FLACFrameSamples(frame); got != 320 {
			t.Fatalf("%x: block size %d, want 320", tc.number, got)
		}
	}
}
