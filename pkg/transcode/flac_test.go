package transcode

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/pion/rtp"
)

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
		{core.CodecPCML, 48000, 2, 48000},
		{core.CodecPCML, 96000, 2, 96000},
		{core.CodecPCM, 96000, 1, 96000},
		{core.CodecPCML, 44100, 2, 44100},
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
		if dst == nil || dst.Name != core.CodecFLAC || dst.ClockRate != tt.want || dst.Channels != max(tt.channels, 1) || dst.IsRTP() {
			t.Fatalf("%v: unexpected output %v", src, dst)
		}
		// Every format accepted during negotiation must have a working encoder.
		if Handler(dst, src, func(*rtp.Packet) {}) == nil {
			t.Fatalf("%v: no encoder for %v", src, dst)
		}
	}
}

func TestG722FLAC(t *testing.T) {
	src := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	dst := FLACCodec(src)
	if dst == nil || dst.ClockRate != 16000 || dst.Channels != 1 {
		t.Fatalf("unexpected FLAC codec: %v", dst)
	}
	if Handler(&core.Codec{Name: core.CodecFLAC}, src, func(*rtp.Packet) {}) != nil {
		t.Fatal("invalid FLAC rate accepted")
	}
	var frames int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if flac.FrameSamples(p.Payload) != 320 || p.Timestamp != uint32(frames*320) {
			t.Fatalf("frame %d: samples=%d ts=%d", frames, flac.FrameSamples(p.Payload), p.Timestamp)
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

func TestHandlerFLAC(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCML, ClockRate: 96000, Channels: 2}
	dst := FLACCodec(src)
	for _, invalid := range []*core.Codec{
		nil,
		{Name: core.CodecPCML, ClockRate: 48000, Channels: 2},
		{Name: core.CodecPCML, ClockRate: 96000, Channels: 1},
		{Name: core.CodecPCML, ClockRate: 96000, Channels: 3},
		{Name: core.CodecOpus, ClockRate: 48000, Channels: 2},
	} {
		if Handler(dst, invalid, func(*rtp.Packet) {}) != nil {
			t.Fatalf("unsupported FLAC input: %v", invalid)
		}
	}

	// Direct encoding keeps the original packet timestamp and sample count.
	var got int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Timestamp != 12345 || flac.FrameSamples(p.Payload) != 160 {
			t.Fatalf("unexpected FLAC packet: timestamp=%d samples=%d", p.Timestamp, flac.FrameSamples(p.Payload))
		}
		got++
	})
	if h == nil {
		t.Fatal("missing FLAC handler")
	}
	p := &rtp.Packet{Payload: make([]byte, 160*4)}
	p.Timestamp = 12345
	h(p)
	if got != 1 || len(p.Payload) != 160*4 {
		t.Fatal("wrong packet count or modified source packet")
	}
}
