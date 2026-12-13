package flac

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

func TestEncoder(t *testing.T) {
	for _, codec := range []string{core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML} {
		width := 1
		if codec == core.CodecPCM || codec == core.CodecPCML {
			width = 2
		}
		var got []uint32
		h := Encoder(codec, 16000, 1, func(p *rtp.Packet) {
			got = append(got, FrameSamples(p.Payload))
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

func TestWriteNumber(t *testing.T) {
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
		n := writeNumber(b[:], tc.number)
		if got := hex.EncodeToString(b[:n]); got != tc.want {
			t.Fatalf("%x: got %s, want %s", tc.number, got, tc.want)
		}

		// Verify the block size remains readable after any number length.
		frame := append([]byte{0xff, 0xf9, 0x74, 0x08}, b[:n]...)
		frame = append(frame, 0x01, 0x3f) // 320 samples - 1
		if got := FrameSamples(frame); got != 320 {
			t.Fatalf("%x: block size %d, want 320", tc.number, got)
		}
	}
}

func TestHeader(t *testing.T) {
	for _, rate := range []uint32{8000, 44100, 96000} {
		for _, channels := range []uint16{0, 1, 2} {
			b := Header(true, rate, channels)
			if string(b[:4]) != "fLaC" || binary.BigEndian.Uint32(b[18:22])>>12 != rate ||
				uint16(b[20]>>1&7)+1 != max(channels, 1) || b[21]>>4 != 15 {
				t.Fatalf("incorrect STREAMINFO: %x", b)
			}
		}
	}
}

func TestEncoderStereo(t *testing.T) {
	for _, tt := range []struct {
		codec string
		input []byte
		want  []byte
	}{
		{core.CodecPCM, []byte{0x12, 0x34, 0xfe, 0xdc, 0x56, 0x78, 0x80, 0x00}, []byte{0x02, 0x12, 0x34, 0x56, 0x78, 0x02, 0xfe, 0xdc, 0x80, 0x00}},
		{core.CodecPCML, []byte{0x34, 0x12, 0xdc, 0xfe, 0x78, 0x56, 0x00, 0x80}, []byte{0x02, 0x12, 0x34, 0x56, 0x78, 0x02, 0xfe, 0xdc, 0x80, 0x00}},
		{core.CodecPCMA, []byte{0x11, 0x22, 0x33, 0x44}, nil},
		{core.CodecPCMU, []byte{0x11, 0x22, 0x33, 0x44}, nil},
	} {
		t.Run(tt.codec, func(t *testing.T) {
			want := tt.want
			if want == nil {
				decode := pcm.PCMAtoPCM
				if tt.codec == core.CodecPCMU {
					decode = pcm.PCMUtoPCM
				}
				for ch := 0; ch < 2; ch++ {
					want = append(want, 0x02)
					for i := ch; i < len(tt.input); i += 2 {
						want = binary.BigEndian.AppendUint16(want, uint16(decode(tt.input[i])))
					}
				}
			}
			var frames int
			h := Encoder(tt.codec, 96000, 2, func(p *rtp.Packet) {
				b := p.Payload
				if FrameSamples(b) != 2 || b[3] != 0x18 || b[4] != byte(frames*2) {
					t.Fatalf("incorrect stereo frame header: %x", b[:8])
				}
				if !bytes.Equal(b[8:len(b)-2], want) {
					t.Fatalf("subframes: %x, want %x", b[8:len(b)-2], want)
				}
				frames++
			})
			h(&rtp.Packet{Payload: tt.input[:len(tt.input)-1]})
			h(&rtp.Packet{Payload: tt.input})
			h(&rtp.Packet{Payload: tt.input})
			if frames != 2 {
				t.Fatalf("frames: %d", frames)
			}
		})
	}
}
