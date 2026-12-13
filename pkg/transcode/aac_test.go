package transcode

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func autoAAC(src *core.Codec) *core.Codec {
	return OutputCodec(&core.Codec{Name: core.CodecAAC}, src)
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

func TestAACEncodeFormat(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	dst := autoAAC(src)
	if dst == nil || !CanTranscode(dst, src) {
		t.Fatal("valid AAC output rejected")
	}

	rtpCodec := *dst
	rtpCodec.PayloadType = 96
	if !CanTranscode(&rtpCodec, src) {
		t.Fatal("valid AAC RTP output rejected")
	}

	for _, invalid := range []*core.Codec{
		nil,
		{Name: core.CodecAAC},
		{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=1408;sizelength=6", PayloadType: 96},
		{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=1408;mode=AAC-lbr", PayloadType: 96},
		aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACELD, 24000, 1, false)),
		aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 12345, 1, false)),
	} {
		if CanTranscode(invalid, src) || Handler(invalid, src, func(*rtp.Packet) {}) != nil {
			t.Fatalf("unsupported output accepted: %v", invalid)
		}
	}
	if autoAAC(&core.Codec{Name: core.CodecPCM, ClockRate: 12345}) != nil || autoAAC(nil) != nil {
		t.Fatal("unsupported automatic AAC format")
	}
}

func TestMatchAACEncode(t *testing.T) {
	pcm := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	aacInput := autoAAC(pcm)
	aacOutput := &core.Codec{Name: core.CodecAAC}
	flac := &core.Codec{Name: core.CodecFLAC}
	for _, tt := range []struct {
		inputs, outputs  []*core.Codec
		wantSrc, wantDst *core.Codec
	}{
		{[]*core.Codec{pcm}, []*core.Codec{aacOutput}, pcm, aacOutput},
		{[]*core.Codec{pcm}, []*core.Codec{aacOutput, flac}, pcm, flac},
		{[]*core.Codec{pcm, aacInput}, []*core.Codec{flac, aacOutput}, aacInput, aacOutput},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: tt.inputs}
		dst := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: tt.outputs, AllowTranscode: true}
		if a, b := MatchMedia(src, dst); a != tt.wantSrc || b != tt.wantDst {
			t.Fatalf("unexpected forward match %v -> %v", a, b)
		}
		if b, a := MatchMedia(dst, src); a != tt.wantSrc || b != tt.wantDst {
			t.Fatalf("unexpected reverse match %v -> %v", a, b)
		}
	}
}
