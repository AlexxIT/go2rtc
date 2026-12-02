package pcm

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestG722Transcode(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile("../g722/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	encoded, decoded, input := read("encoded.g722"), read("decoded.pcm"), read("input.pcm")
	if got := Transcode(linear, wide)(encoded); !bytes.Equal(got, decoded) {
		t.Fatal("G.722 decode differs from FFmpeg")
	}
	if got := Transcode(wide, linear)(input); !bytes.Equal(got, encoded) {
		t.Fatal("G.722 encode differs from FFmpeg")
	}
	f := Transcode(wide, linear)
	var got []byte
	for i := 0; i < len(input); i += 4 {
		got = append(got, f(input[i:i+4])...)
	}
	if !bytes.Equal(got, encoded) {
		t.Fatal("chunked PCM input changed encoded stream")
	}
	if got := Transcode(wide, wide)(encoded); !bytes.Equal(got, encoded) {
		t.Fatal("G.722 passthrough changed data")
	}
	for _, name := range []string{core.CodecPCMA, core.CodecPCMU} {
		narrow := &core.Codec{Name: name, ClockRate: 8000}
		if got := Transcode(narrow, wide)(encoded[:160]); len(got) != 160 {
			t.Fatalf("%s: %d bytes", name, len(got))
		}
		if got := Transcode(wide, narrow)(make([]byte, 160)); len(got) != 160 {
			t.Fatalf("%s to G.722: %d bytes", name, len(got))
		}
	}
	if n := BytesPerFrame(wide); n != 0 {
		t.Fatalf("G.722 is not a PCM frame format: %d", n)
	}
}

func TestG722TranscodeTimestamps(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	narrow := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	for _, tc := range []struct {
		dst, src      *core.Codec
		input, output int
		ticks         uint32
	}{
		{linear, wide, 160, 640, 320},
		{narrow, wide, 160, 160, 160},
		{wide, linear, 640, 160, 160},
		{wide, narrow, 160, 160, 160},
	} {
		var ts uint32
		n := 0
		h := TranscodeHandler(tc.dst, tc.src, func(p *rtp.Packet) {
			ts += tc.ticks
			n++
			if p.Timestamp != ts || len(p.Payload) != tc.output {
				t.Fatalf("%s -> %s: timestamp=%d size=%d", tc.src, tc.dst, p.Timestamp, len(p.Payload))
			}
		})
		for i := 0; i < 3; i++ {
			h(&rtp.Packet{Payload: make([]byte, tc.input)})
		}
		if n != 3 {
			t.Fatalf("packets: %d", n)
		}
	}
	var got []uint32
	h := TranscodeHandler(wide, linear, func(p *rtp.Packet) { got = append(got, p.Timestamp) })
	for i := 0; i < 2; i++ {
		h(&rtp.Packet{Payload: []byte{0, 0, 0, 0}})
	}
	if !slices.Equal(got, []uint32{1, 2}) {
		t.Fatalf("odd chunks timestamps: %v", got)
	}
}

func TestG722OddSamples(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	dst := &core.Codec{Name: core.CodecG722, ClockRate: 8000}

	f := Transcode(dst, src)

	if got := f(make([]byte, 2)); len(got) != 0 {
		t.Fatal("unpaired PCM sample must be ignored")
	}

	if got := f(make([]byte, 6)); len(got) != 1 {
		t.Fatal("expected one encoded byte from three PCM samples")
	}
}

func TestG722Split(t *testing.T) {
	var sizes []int
	var ticks []uint32
	h := SplitG722(func(p *rtp.Packet) { sizes = append(sizes, len(p.Payload)); ticks = append(ticks, p.Timestamp) })
	h(&rtp.Packet{Header: rtp.Header{Timestamp: 2501}, Payload: make([]byte, 2501)})
	if !slices.Equal(sizes, []int{1000, 1000, 501}) || !slices.Equal(ticks, []uint32{0, 1000, 2000}) {
		t.Fatalf("G.722 split: %v %v", sizes, ticks)
	}
}

func TestG722FLAC(t *testing.T) {
	var frames int
	h := G722ToFLAC(func(p *rtp.Packet) {
		frames++
		if FLACFrameSamples(p.Payload) != 320 || p.Timestamp != uint32(frames*320) {
			t.Fatalf("frame %d: samples=%d ts=%d", frames, FLACFrameSamples(p.Payload), p.Timestamp)
		}
	})
	for range 3500 {
		h(&rtp.Packet{Payload: make([]byte, 160)})
	}
	if frames != 3500 {
		t.Fatalf("frames: %d", frames)
	}
}
