package transcode

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/pion/rtp"
)

func TestOpusTranscode(t *testing.T) {
	for _, channels := range []uint8{1, 2} {
		linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: channels}
		codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: channels, PayloadType: 111}
		if !CanTranscode(codec, linear) || !CanTranscode(linear, codec) {
			t.Fatal("Opus conversion not supported")
		}
		if Bytes(codec, linear) != nil {
			t.Fatal("Bytes must not buffer Opus output")
		}

		var packets [][]byte
		var copies [][]byte
		h := Handler(codec, linear, func(p *rtp.Packet) {
			i := len(packets)
			if p.Timestamp != uint32(i)*960 || p.SequenceNumber != uint16(i) || p.PayloadType != codec.PayloadType {
				t.Fatalf("unexpected RTP header: %+v", p.Header)
			}
			if len(p.Payload) != 80*int(channels) {
				t.Fatalf("unexpected Opus payload size: %d", len(p.Payload))
			}
			packets = append(packets, p.Payload)
			copies = append(copies, bytes.Clone(p.Payload))
		})
		if h == nil {
			t.Fatal("missing Opus encoder")
		}

		// Ten milliseconds followed by fifty must emit exactly three packets.
		pcm := make([]byte, 960*int(channels)*2)
		for i := 0; i < len(pcm)/2; i++ {
			x := int16(12000 * math.Sin(float64(i/int(channels))*0.17))
			binary.LittleEndian.PutUint16(pcm[2*i:], uint16(x))
		}
		first := &rtp.Packet{Payload: pcm[:160*int(channels)*2]}
		first.Timestamp = 12345
		h(first)
		if len(packets) != 0 {
			t.Fatal("partial Opus frame emitted")
		}
		h(&rtp.Packet{Payload: pcm[len(first.Payload):]})
		if len(packets) != 3 || first.Timestamp != 12345 || len(first.Payload) != 160*int(channels)*2 {
			t.Fatal("wrong packet count or modified source packet")
		}

		decode := Bytes(linear, codec)
		if decode == nil {
			t.Fatal("missing Opus decoder")
		}
		for i, packet := range packets {
			if !bytes.Equal(packet, copies[i]) {
				t.Fatal("emitted Opus payload was overwritten")
			}
			out := decode(packet)
			if len(out) != 320*int(channels)*2 {
				t.Fatalf("unexpected PCM size: %d", len(out))
			}
			if bytes.Equal(out, make([]byte, len(out))) {
				t.Fatal("non-silent input decoded as silence")
			}
		}
	}
}

func TestOpusTranscodeDuration(t *testing.T) {
	codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	encoder, err := opus.NewCELTEncoder(16000, 1, 24000)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, encoder.FrameSamples())
	for i := range pcm {
		pcm[i] = int16(12000 * math.Sin(float64(i)*0.17))
	}

	// Six 20 ms mono frames in one packet. The negotiated decoder format
	// stays stereo at 48 kHz, even when the packet itself contains mono.
	var packet []byte
	for i := 0; i < 6; i++ {
		frame := make([]byte, encoder.PacketSize())
		if _, err = encoder.Encode(frame, pcm); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			packet = []byte{frame[0] | 3, 6}
		}
		packet = append(packet, frame[1:]...)
	}

	var count int
	h := Handler(linear, codec, func(p *rtp.Packet) {
		if p.Timestamp != uint32(count)*1920 || len(p.Payload) != 1920*2 {
			t.Fatalf("wrong duration or PCM size: %d, %d", p.Timestamp, len(p.Payload))
		}
		count++
	})
	if h == nil {
		t.Fatal("missing decoder")
	}
	h(&rtp.Packet{Payload: packet})
	h(&rtp.Packet{Payload: []byte{0xff}}) // Missing frame count.
	h(&rtp.Packet{Payload: packet})
	if count != 2 {
		t.Fatalf("emitted %d packets, want 2", count)
	}
}

func TestMatchOpus(t *testing.T) {
	codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	pcm16 := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	pcm48 := &core.Codec{Name: core.CodecPCML, ClockRate: 48000}
	input := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{wide, codec}}
	output := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, AllowTranscode: true, Codecs: []*core.Codec{pcm16, pcm48}}

	// Opus can now preserve the nominal 48 kHz output rate.
	if a, b := MatchMedia(input, output); a != codec || b != pcm48 {
		t.Fatalf("Opus decode negotiation: %v, %v", a, b)
	}
	if a, b := MatchMedia(output, input); a != pcm48 || b != codec {
		t.Fatalf("reverse negotiation: %v, %v", a, b)
	}
	if got := MatchCodec(output, codec); got != pcm48 {
		t.Fatalf("reconnect: %v", got)
	}

	// Existing copy and cheaper equal-bandwidth conversions take priority.
	output.Codecs = []*core.Codec{pcm48, codec}
	if a, b := MatchMedia(input, output); a != codec || b != codec {
		t.Fatalf("Opus copy negotiation: %v, %v", a, b)
	}
	input.Codecs = []*core.Codec{pcm16}
	output.Codecs = []*core.Codec{codec, wide}
	if a, b := MatchMedia(input, output); a != pcm16 || b != wide {
		t.Fatalf("equal-bandwidth conversion: %v, %v", a, b)
	}
	output.Codecs = []*core.Codec{codec}
	if a, b := MatchMedia(input, output); a != pcm16 || b != codec {
		t.Fatalf("Opus encode negotiation: %v, %v", a, b)
	}
	output.AllowTranscode = false
	if a, b := MatchMedia(input, output); a != nil || b != nil {
		t.Fatalf("conversion not allowed: %v, %v", a, b)
	}
}
