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

// Generate valid access units and reference PCM using the standalone codec.
func testAACFrames(t *testing.T, rate uint32, channels int) (*core.Codec, [][]byte, [][]byte) {
	t.Helper()
	enc, err := aac.NewEncoder(rate, channels, int(rate)*2*channels)
	if err != nil {
		t.Fatal(err)
	}
	conf := enc.Config()
	dec, err := aac.NewDecoder(conf)
	if err != nil {
		t.Fatal(err)
	}
	var units, linear [][]byte
	samples := make([]int16, aac.AUTime*channels)
	for frame := range 3 {
		for i := range samples {
			samples[i] = int16((i*97+frame*313)%16384 - 8192)
		}
		unit, err := enc.Encode(nil, samples)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := dec.Decode(nil, unit)
		if err != nil || len(decoded) != len(samples) {
			t.Fatalf("decoded samples=%d: %v", len(decoded), err)
		}
		b := make([]byte, len(decoded)*2)
		for i, v := range decoded {
			binary.BigEndian.PutUint16(b[i*2:], uint16(v))
		}
		units = append(units, unit)
		linear = append(linear, b)
	}
	return aac.ConfigToCodec(conf), units, linear
}

func TestAACDecode(t *testing.T) {
	for _, rate := range []uint32{7350, 8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000} {
		for _, channels := range []int{1, 2} {
			src, units, linear := testAACFrames(t, rate, channels)
			reference := &core.Codec{Name: core.CodecPCM, ClockRate: rate, Channels: uint8(channels)}
			for _, dst := range []*core.Codec{
				{Name: core.CodecPCM, ClockRate: rate, Channels: uint8(channels)},
				{Name: core.CodecPCML, ClockRate: 48000, Channels: 2},
				{Name: core.CodecPCMA, ClockRate: 8000},
				{Name: core.CodecPCMU, ClockRate: 8000},
				{Name: core.CodecG722, ClockRate: 8000},
			} {
				got, want := Bytes(dst, src), Bytes(dst, reference)
				if got == nil || !CanTranscode(dst, src) || !CanTranscode(src, dst) {
					t.Fatalf("unexpected conversion capability: %s to %s", src, dst)
				}
				for i, unit := range units {
					if b := got([]byte{0xff}); len(b) != 0 {
						t.Fatal("invalid access unit produced output")
					}
					if b, ref := got(unit), want(linear[i]); !bytes.Equal(b, ref) {
						t.Fatalf("%s to %s, frame %d: different output", src, dst, i)
					}
				}
			}
		}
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

func TestMatchAAC(t *testing.T) {
	src := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 16000, 1, false))
	pcma := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, Channels: 2}
	flac := &core.Codec{Name: core.CodecFLAC}
	aacCopy := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1}
	eld := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false))
	eldCopy := *eld
	for _, tt := range []struct {
		inputs, outputs  []*core.Codec
		wantSrc, wantDst *core.Codec
	}{
		{[]*core.Codec{src}, []*core.Codec{pcma, wide}, src, wide},
		{[]*core.Codec{src, linear}, []*core.Codec{pcma}, linear, pcma},
		{[]*core.Codec{src, linear}, []*core.Codec{pcma, aacCopy}, src, aacCopy},
		{[]*core.Codec{src}, []*core.Codec{flac}, src, flac},
		{[]*core.Codec{eld}, []*core.Codec{pcma, wide, flac}, nil, nil},
		{[]*core.Codec{eld}, []*core.Codec{&eldCopy}, eld, &eldCopy},
	} {
		a := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
		b := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
		if x, y := MatchMedia(a, b); x != tt.wantSrc || y != tt.wantDst {
			t.Fatalf("forward: %v -> %v, want %v -> %v", x, y, tt.wantSrc, tt.wantDst)
		}
		if y, x := MatchMedia(b, a); x != tt.wantSrc || y != tt.wantDst {
			t.Fatalf("reverse: %v -> %v, want %v -> %v", x, y, tt.wantSrc, tt.wantDst)
		}
	}
}

func TestAACUnsupportedInput(t *testing.T) {
	dst := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	for _, fmtp := range []string{"", "config=140c", "config=1408;sizelength=6", "config=1210"} {
		src := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, PayloadType: 96, FmtpLine: fmtp}
		if CanTranscode(dst, src) || Bytes(dst, src) != nil || Handler(dst, src, func(*rtp.Packet) {}) != nil || FLACCodec(src) != nil {
			t.Fatalf("unsupported AAC input accepted: %s", fmtp)
		}
	}
}
