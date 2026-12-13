package transcode

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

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

func TestAACRTP(t *testing.T) {
	src, units, linear := testAACFrames(t, 44100, 2)
	dst := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	reference := &core.Codec{Name: core.CodecPCM, ClockRate: src.ClockRate, Channels: src.Channels}
	ref := Bytes(dst, reference)
	src.PayloadType = 96
	var seq uint16
	var ts uint32
	h := Handler(dst, src, func(p *rtp.Packet) {
		if int(seq) >= len(linear) || p.Version != 2 || p.SequenceNumber != seq || p.Timestamp != ts ||
			!bytes.Equal(p.Payload, ref(linear[seq])) {
			t.Fatalf("unexpected RTP output: seq=%d ts=%d bytes=%d", p.SequenceNumber, p.Timestamp, len(p.Payload))
		}
		seq++
		ts += uint32(len(p.Payload) / pcm.BytesPerRTPTick(dst))
	})
	if h == nil {
		t.Fatal("missing handler")
	}

	// Malformed headers, then two access units in one RTP packet.
	h(&rtp.Packet{Payload: []byte{0, 16, 0}})
	payload := []byte{0, 32}
	for _, unit := range units[:2] {
		payload = binary.BigEndian.AppendUint16(payload, uint16(len(unit))<<3)
	}
	payload = append(payload, units[0]...)
	payload = append(payload, units[1]...)
	p := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 123, PayloadType: src.PayloadType}, Payload: payload}
	h(p)
	if seq != 2 || p.SequenceNumber != 123 || !bytes.Equal(p.Payload, payload) {
		t.Fatal("incorrect AU splitting or modified input")
	}
	// A later single-AU packet continues the output sequence and clock.
	payload = binary.BigEndian.AppendUint16([]byte{0, 16}, uint16(len(units[2]))<<3)
	h(&rtp.Packet{Payload: append(payload, units[2]...)})
	if seq != 3 || ts != uint32(3*aac.AUTime*8000/44100) {
		t.Fatalf("packets=%d, timestamp=%d", seq, ts)
	}
}

func TestAACFLAC(t *testing.T) {
	src, units, linear := testAACFrames(t, 48000, 2)
	dst := FLACCodec(src)
	if dst == nil || dst.ClockRate != 48000 || dst.Channels != 2 || dst.IsRTP() {
		t.Fatalf("unexpected FLAC format %v", dst)
	}
	var want []byte
	ref := flac.Encoder(core.CodecPCM, dst.ClockRate, dst.Channels, func(p *rtp.Packet) {
		want = p.Payload
	})
	var count int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Timestamp != uint32(count*aac.AUTime) || p.SequenceNumber != uint16(count) ||
			flac.FrameSamples(p.Payload) != aac.AUTime || !bytes.Equal(p.Payload, want) {
			t.Fatal("AAC to FLAC differs from decoded PCM reference")
		}
		count++
	})
	if h == nil {
		t.Fatal("missing FLAC handler")
	}
	for i, unit := range units {
		ref(&rtp.Packet{Payload: linear[i]})
		h(&rtp.Packet{Payload: unit})
	}
	if count != len(units) {
		t.Fatalf("FLAC frames=%d", count)
	}
}

func TestAACEncode(t *testing.T) {
	for _, rate := range []uint32{7350, 8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000} {
		for _, channels := range []int{1, 2} {
			src := &core.Codec{Name: core.CodecPCML, ClockRate: rate, Channels: uint8(channels)}
			dst := autoAAC(src)
			if dst == nil || dst.ClockRate != rate || dst.Channels != uint8(channels) || dst.IsRTP() {
				t.Fatalf("%s: unexpected output %v", src, dst)
			}
			encoder, err := aac.NewEncoder(rate, channels, int(rate)*channels*2)
			if err != nil {
				t.Fatal(err)
			}
			decoder, err := aac.NewDecoder(aac.LCConfig(dst))
			if err != nil {
				t.Fatal(err)
			}
			const frames = 3
			frameSize := aac.AUTime * channels
			input := make([]byte, (frames*frameSize+17*channels)*2)
			samples := make([]int16, len(input)/2)
			for i := range samples {
				samples[i] = int16((i*97)%16384 - 8192)
				binary.LittleEndian.PutUint16(input[2*i:], uint16(samples[i]))
			}
			var want [][]byte
			for i := range frames {
				unit, err := encoder.Encode(nil, samples[i*frameSize:(i+1)*frameSize])
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, unit)
			}

			for _, chunked := range []bool{false, true} {
				var got [][]byte
				decoder.Reset()
				h := Handler(dst, src, func(p *rtp.Packet) {
					n := len(got)
					if n >= frames || p.SequenceNumber != uint16(n) || p.Timestamp != uint32(n*aac.AUTime) || p.Version != aac.RTPPacketVersionAAC {
						t.Fatalf("%s: unexpected AAC packet: seq=%d timestamp=%d", src, p.SequenceNumber, p.Timestamp)
					}
					if !bytes.Equal(p.Payload, want[n]) {
						t.Fatalf("%s: frame %d differs from standalone encoder", src, n)
					}
					decoded, err := decoder.Decode(nil, p.Payload)
					if err != nil || len(decoded) != frameSize {
						t.Fatalf("%s: invalid AAC output: %v", src, err)
					}
					got = append(got, p.Payload)
				})
				if h == nil || !CanTranscode(dst, src) || Bytes(dst, src) != nil {
					t.Fatalf("%s: unexpected encoder capability", src)
				}
				for i := 0; i < len(input); {
					n := len(input) - i
					if chunked {
						n = min(n, (1+i%137)*channels*2)
					}
					p := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 123, Timestamp: 456}, Payload: input[i : i+n]}
					h(p)
					if p.Version != 2 || p.SequenceNumber != 123 || p.Timestamp != 456 || len(p.Payload) != n {
						t.Fatal("source packet modified")
					}
					i += n
					h(&rtp.Packet{})
				}
				if len(got) != frames {
					t.Fatalf("%s: got %d access units, want %d", src, len(got), frames)
				}
				for i := range got {
					if !bytes.Equal(got[i], want[i]) {
						t.Fatal("emitted access unit overwritten")
					}
				}
			}
		}
	}
}

func TestAACEncodeConversion(t *testing.T) {
	// Verify the same sample pipeline is used for rate, channel and codec
	// conversion before AAC encoding.
	dst := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 2, false))
	linear := &core.Codec{Name: core.CodecPCM, ClockRate: dst.ClockRate, Channels: dst.Channels}
	for _, src := range []*core.Codec{
		{Name: core.CodecPCMA, ClockRate: 8000},
		{Name: core.CodecPCMU, ClockRate: 16000},
		{Name: core.CodecG722, ClockRate: 8000},
		{Name: core.CodecPCML, ClockRate: 48000, Channels: 2},
	} {
		input := make([]byte, 12000)
		for i := range input {
			input[i] = byte(i*31 + i/7)
		}
		pcm := Bytes(linear, src)(input)
		ref, err := aac.NewEncoder(dst.ClockRate, int(dst.Channels), int(dst.ClockRate)*int(dst.Channels)*2)
		if err != nil {
			t.Fatal(err)
		}
		frameSize := aac.AUTime * int(dst.Channels)
		var count int
		h := Handler(dst, src, func(p *rtp.Packet) {
			frame := make([]int16, frameSize)
			for i := range frame {
				frame[i] = int16(binary.BigEndian.Uint16(pcm[2*(count*frameSize+i):]))
			}
			want, err := ref.Encode(nil, frame)
			if err != nil || !bytes.Equal(p.Payload, want) || p.Timestamp != uint32(count*aac.AUTime) {
				t.Fatalf("%s: frame %d differs from reference", src, count)
			}
			count++
		})
		if h == nil {
			t.Fatalf("%s: missing encoder", src)
		}
		h(&rtp.Packet{Payload: input})
		if count != len(pcm)/2/frameSize {
			t.Fatalf("%s: got %d units, want %d", src, count, len(pcm)/2/frameSize)
		}
	}
}

func TestAACReencodeRTP(t *testing.T) {
	src, units, _ := testAACFrames(t, 48000, 2)
	dst := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 24000, 1, false))
	var want [][]byte
	ref := Handler(dst, src, func(p *rtp.Packet) { want = append(want, p.Payload) })
	for _, unit := range units {
		ref(&rtp.Packet{Payload: unit})
	}
	src.PayloadType = 96
	var count int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if count >= len(want) || !bytes.Equal(p.Payload, want[count]) || p.Timestamp != uint32(count*aac.AUTime) {
			t.Fatal("AAC RTP reencoding differs from raw input")
		}
		count++
	})
	payload := []byte{0, byte(16 * len(units))}
	for _, unit := range units {
		payload = binary.BigEndian.AppendUint16(payload, uint16(len(unit))<<3)
	}
	for _, unit := range units {
		payload = append(payload, unit...)
	}
	h(&rtp.Packet{Payload: payload})
	if count != len(want) || count != 1 {
		t.Fatalf("got %d units, want %d", count, len(want))
	}
}

func TestAACEncodeRTP(t *testing.T) {
	t.Run("PCMU with FMTP", func(t *testing.T) {
		testAACEncodeRTP(t, &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, false)
	})
	t.Run("G722 without FMTP", func(t *testing.T) {
		testAACEncodeRTP(t, &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}, true)
	})
}

func testAACEncodeRTP(t *testing.T, src *core.Codec, omitFMTP bool) {
	t.Helper()
	dst := autoAAC(src)
	if dst == nil {
		t.Fatal("missing AAC output")
	}
	dst.PayloadType = 97

	decoder, err := aac.NewDecoder(aac.LCConfig(dst))
	if err != nil {
		t.Fatal(err)
	}

	// The reference decoder knows the expected configuration even when the
	// camera does not advertise it.
	if omitFMTP {
		dst.FmtpLine = ""
	}

	var count int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Version != 2 || !p.Marker || p.PayloadType != 97 ||
			p.SequenceNumber != uint16(count) || p.Timestamp != uint32(count*aac.AUTime) {
			t.Fatalf("unexpected RTP header: %+v", p.Header)
		}
		if len(p.Payload) < 4 || binary.BigEndian.Uint16(p.Payload) != 16 ||
			int(binary.BigEndian.Uint16(p.Payload[2:])>>3) != len(p.Payload)-4 {
			t.Fatal("invalid AAC AU header")
		}
		samples, err := decoder.Decode(nil, p.Payload[4:])
		if err != nil || len(samples) != aac.AUTime {
			t.Fatalf("invalid AAC access unit: %v", err)
		}
		count++
	})
	if h == nil || !CanTranscode(dst, src) || Bytes(dst, src) != nil {
		t.Fatal("unexpected RTP AAC capability")
	}

	// The first packet is shorter than one AAC frame. The second completes
	// two frames, both of which must be emitted with their own RTP headers.
	h(&rtp.Packet{Payload: make([]byte, 160)})
	if count != 0 {
		t.Fatal("partial AAC frame emitted")
	}
	// G.722 produces two PCM samples per input byte, unlike G.711.
	frameBytes := aac.AUTime * int(src.ClockRate) / int(dst.ClockRate)
	h(&rtp.Packet{Payload: make([]byte, 2*frameBytes-160)})
	if count != 2 {
		t.Fatalf("got %d AAC packets, want 2", count)
	}
}

func TestHandlerPayloadType(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
	for _, dst := range []*core.Codec{
		{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
		{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9},
		{Name: core.CodecPCM, ClockRate: 8000, PayloadType: 96},
		{Name: core.CodecPCML, ClockRate: 8000, PayloadType: core.PayloadTypeRAW},
	} {
		want := dst.PayloadType
		if !dst.IsRTP() {
			want = src.PayloadType
		}
		count := 0
		h := Handler(dst, src, func(p *rtp.Packet) {
			count++
			if p.PayloadType != want {
				t.Fatalf("%s: payload type %d, want %d", dst, p.PayloadType, want)
			}
		})
		if h == nil {
			t.Fatalf("%s: unsupported conversion", dst)
		}
		p := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: src.PayloadType}, Payload: make([]byte, 160)}
		h(p)
		if count != 1 || p.PayloadType != src.PayloadType {
			t.Fatalf("%s: unexpected output or modified input", dst)
		}
	}
}
