package transcode

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestTranscodeTimestamps(t *testing.T) {
	for _, tc := range []struct {
		src, dst      core.Codec
		input, output int
		ticks         uint32
	}{
		{core.Codec{Name: core.CodecPCM, ClockRate: 16000}, core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, 640, 160, 160},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, core.Codec{Name: core.CodecPCML, ClockRate: 16000}, 160, 640, 320},
		{core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2}, core.Codec{Name: core.CodecPCM, ClockRate: 8000}, 640, 320, 160},
		{core.Codec{Name: core.CodecPCM, ClockRate: 8000}, core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2}, 320, 640, 160},
	} {
		var ts uint32
		var count int
		h := Handler(&tc.dst, &tc.src, func(p *rtp.Packet) {
			count++
			if p.Timestamp != ts || len(p.Payload) != tc.output*count {
				t.Fatalf("%v to %v: ts=%d bytes=%d", tc.src, tc.dst, p.Timestamp, len(p.Payload))
			}
			ts += tc.ticks * uint32(count)
		})
		h(&rtp.Packet{})
		for i := 1; i <= 3; i++ {
			h(&rtp.Packet{Payload: make([]byte, tc.input*i)})
		}
		if count != 3 {
			t.Fatalf("packets: %d", count)
		}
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
		h := Handler(tc.dst, tc.src, func(p *rtp.Packet) {
			if p.Timestamp != ts || len(p.Payload) != tc.output {
				t.Fatalf("%s -> %s: timestamp=%d size=%d", tc.src, tc.dst, p.Timestamp, len(p.Payload))
			}
			ts += tc.ticks
			n++
		})
		for range 3 {
			h(&rtp.Packet{Payload: make([]byte, tc.input)})
		}
		if n != 3 {
			t.Fatalf("packets: %d", n)
		}
	}
}

func TestG722ResampleTimestamps(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 44100}
	dst := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	input := make([]byte, int(src.ClockRate)*2)
	for i := range len(input) / 2 {
		binary.BigEndian.PutUint16(input[2*i:], uint16(i*1237))
	}
	want := Bytes(dst, src)(input)
	if len(want) != int(dst.ClockRate) {
		t.Fatalf("expected one second of G.722, got %d bytes", len(want))
	}

	var got []byte
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Timestamp != uint32(len(got)) || len(p.Payload) == 0 {
			t.Fatalf("timestamp=%d, size=%d", p.Timestamp, len(p.Payload))
		}
		got = append(got, p.Payload...)
	})

	// Vary the packet size to produce fractional resampling intervals and
	// odd sample counts at the encoder input.
	for i := 0; i < len(input); {
		n := min(2*(1+i%137), len(input)-i)
		h(&rtp.Packet{Payload: input[i : i+n]})
		i += n
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("chunked G.722 output: %d bytes, want %d", len(got), len(want))
	}
}

func TestStereoResampleTimestamps(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCML, ClockRate: 96000, Channels: 2}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: 44100, Channels: 2}
	input := make([]byte, int(src.ClockRate)*4)
	for i := 0; i < len(input); i += 4 {
		binary.LittleEndian.PutUint16(input[i:], 0x1234)
		binary.LittleEndian.PutUint16(input[i+2:], 0xfedc)
	}
	var ts uint32
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Timestamp != ts || len(p.Payload)%4 != 0 {
			t.Fatalf("timestamp=%d, size=%d", p.Timestamp, len(p.Payload))
		}
		for i := 0; i < len(p.Payload); i += 4 {
			if binary.BigEndian.Uint16(p.Payload[i:]) != 0x1234 || binary.BigEndian.Uint16(p.Payload[i+2:]) != 0xfedc {
				t.Fatal("stereo separation lost")
			}
		}
		ts += uint32(len(p.Payload) / 4)
	})
	for i := 0; i < len(input); {
		n := min(4*(1+i%137), len(input)-i)
		h(&rtp.Packet{Payload: input[i : i+n]})
		i += n
	}
	if ts != dst.ClockRate {
		t.Fatalf("timestamp=%d, want %d", ts, dst.ClockRate)
	}
}

func TestHandlerSequenceNumber(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: 8000}
	var seq uint16
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.SequenceNumber != seq || p.Timestamp != uint32(seq) || len(p.Payload) != 2 {
			t.Fatalf("sequence=%d timestamp=%d size=%d", p.SequenceNumber, p.Timestamp, len(p.Payload))
		}
		seq++
	})
	for i := range uint16(6) {
		p := &rtp.Packet{Payload: []byte{0, 0}}
		p.SequenceNumber = 100 + i
		h(p)
		if p.SequenceNumber != 100+i {
			t.Fatal("source packet modified")
		}
	}
	if seq != 3 {
		t.Fatalf("emitted %d packets, want 3", seq)
	}
}
