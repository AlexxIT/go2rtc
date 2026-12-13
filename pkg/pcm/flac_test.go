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

func TestFLACCodec(t *testing.T) {
	for _, tt := range []struct {
		name     string
		rate     uint32
		channels uint8
		want     uint32
	}{
		{core.CodecPCMA, 8000, 0, 8000},
		{core.CodecPCMU, 16000, 1, 16000},
		{core.CodecPCM, 22050, 1, 22050},
		{core.CodecPCML, 44100, 1, 44100},
		{core.CodecPCML, 48000, 2, 96000}, // legacy stereo workaround
		{core.CodecPCM, 96000, 1, 96000},
		{core.CodecPCML, 44100, 2, 0}, // 88200 is not supported by the encoder
		{core.CodecPCM, 48000, 3, 0},
		{core.CodecPCM, 0, 1, 0},
		{core.CodecPCM, 12345, 1, 0},
		{core.CodecOpus, 48000, 1, 0},
		{core.CodecFLAC, 48000, 1, 0},
	} {
		src := &core.Codec{Name: tt.name, ClockRate: tt.rate, Channels: tt.channels}
		dst := FLACCodec(src)
		if tt.want == 0 {
			if dst != nil {
				t.Fatalf("%v: unexpected output %v", src, dst)
			}
			continue
		}
		if dst == nil || dst.Name != core.CodecFLAC || dst.ClockRate != tt.want || dst.Channels != 1 || dst.IsRTP() {
			t.Fatalf("%v: unexpected output %v", src, dst)
		}
		// Every format accepted during negotiation must have a working encoder.
		if FLACEncoder(src.Name, dst.ClockRate, func(*rtp.Packet) {}) == nil {
			t.Fatalf("%v: no encoder for %v", src, dst)
		}
	}
}

func TestG722FLAC(t *testing.T) {
	src := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	flac := FLACCodec(src)
	if flac == nil || flac.ClockRate != 16000 || flac.Channels != 1 {
		t.Fatalf("unexpected FLAC codec: %v", flac)
	}
	if FLACEncoder(src.Name, 0, func(*rtp.Packet) {}) != nil {
		t.Fatal("invalid FLAC rate accepted")
	}
	var frames int
	h := FLACEncoder(src.Name, flac.ClockRate, func(p *rtp.Packet) {
		if FLACFrameSamples(p.Payload) != 320 || p.Timestamp != uint32(frames*320) {
			t.Fatalf("frame %d: samples=%d ts=%d", frames, FLACFrameSamples(p.Payload), p.Timestamp)
		}
		frames++
	})
	for range 3500 {
		h(&rtp.Packet{Payload: make([]byte, 160)})
	}
	if frames != 3500 {
		t.Fatalf("frames: %d", frames)
	}
}
