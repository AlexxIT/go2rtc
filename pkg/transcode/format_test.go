package transcode

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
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
		{core.CodecOpus, 48000, 1, 48000},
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

func TestCanTranscode(t *testing.T) {
	mono := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	stereo := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, Channels: 2}
	g711 := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}
	// Mono and stereo conversion support resampling.
	if !CanTranscode(g711, mono) || !CanTranscode(g711, stereo) || !CanTranscode(stereo, stereo) ||
		!CanTranscode(&core.Codec{Name: core.CodecPCML, ClockRate: 96000, Channels: 2}, stereo) {
		t.Fatal("valid format rejected")
	}
	if CanTranscode(mono, nil) || CanTranscode(&core.Codec{Name: core.CodecPCM}, mono) ||
		CanTranscode(&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 3}, stereo) {
		t.Fatal("invalid or multichannel conversion accepted")
	}
	// SDP may omit the mono channel count. It is not a different format.
	if !SameFormat(g711, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}) {
		t.Fatal("implicit and explicit mono must match")
	}
}

func TestCanTranscodeLimits(t *testing.T) {
	valid := &core.Codec{Name: core.CodecPCM, ClockRate: 96000, Channels: 2}
	mono := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	low := &core.Codec{Name: core.CodecPCM, ClockRate: 7350}
	if !CanTranscode(mono, low) || !CanTranscode(low, mono) {
		t.Fatal("7350 Hz must be accepted")
	}
	if !CanTranscode(mono, valid) || !CanTranscode(valid, mono) {
		t.Fatal("96 kHz stereo must be accepted")
	}
	// Apply the same limits to the input and output formats.
	for _, invalid := range []*core.Codec{
		{Name: core.CodecPCM, ClockRate: 96001},
		{Name: core.CodecPCM, ClockRate: 7349},
		{Name: core.CodecPCM, ClockRate: 1},
		{Name: core.CodecPCM, ClockRate: 48000, Channels: 3},
		{Name: core.CodecPCM},
		{Name: core.CodecOpus, ClockRate: 16000},
		{Name: core.CodecOpus, ClockRate: 48000, Channels: 3},
	} {
		if CanTranscode(mono, invalid) || CanTranscode(invalid, mono) {
			t.Fatalf("accepted invalid format: %v", invalid)
		}
	}
}

func TestCanTranscodeG722(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	for _, name := range []string{core.CodecPCMA, core.CodecPCMU, core.CodecPCML} {
		codec := &core.Codec{Name: name, ClockRate: 8000}
		if !CanTranscode(codec, wide) || !CanTranscode(wide, codec) {
			t.Fatalf("conversion with %s rejected", name)
		}
	}
	for _, invalid := range []*core.Codec{
		{Name: core.CodecG722, ClockRate: 16000},
		{Name: core.CodecG722, ClockRate: 8000, Channels: 2},
		{Name: core.CodecG722},
	} {
		if CanTranscode(invalid, linear) || CanTranscode(linear, invalid) {
			t.Fatalf("accepted invalid G.722 format: %v", invalid)
		}
	}
}

func TestOutputCodec(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCML, ClockRate: 48000, Channels: 2}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, Channels: 2, PayloadType: 96}
	if got := OutputCodec(dst, src); got != dst {
		t.Fatal("concrete conversion must keep the negotiated codec")
	}

	// Automatic FLAC preserves stereo without modifying advertised codecs.
	request := &core.Codec{Name: core.CodecFLAC}
	want := core.Codec{Name: core.CodecFLAC, ClockRate: 48000, Channels: 2, PayloadType: core.PayloadTypeRAW}
	if got := OutputCodec(request, src); got == nil || *got != want {
		t.Fatalf("unexpected FLAC output: %v", got)
	}
	if request.ClockRate != 0 || src.ClockRate != 48000 || src.Channels != 2 {
		t.Fatal("codec negotiation modified the advertised format")
	}

	for _, invalid := range []*core.Codec{
		{Name: core.CodecFLAC, ClockRate: 96000}, // concrete FLAC is copy-only
		{Name: core.CodecFLAC, Channels: 1},      // input is stereo
		{Name: core.CodecPCM, ClockRate: 96001, Channels: 2},
	} {
		if got := OutputCodec(invalid, src); got != nil {
			t.Fatalf("unexpected conversion: %v", got)
		}
	}
}

func TestOutputCodecAAC(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCML, ClockRate: 48000, Channels: 2}
	request := &core.Codec{Name: core.CodecAAC}
	out := OutputCodec(request, src)
	if out == nil || out.Name != core.CodecAAC || out.ClockRate != src.ClockRate || out.Channels != src.Channels || out.IsRTP() {
		t.Fatalf("unexpected output: %v", out)
	}
	if OutputCodec(out, src) != out || request.ClockRate != 0 || src.Name != core.CodecPCML {
		t.Fatal("negotiated format modified")
	}
	if OutputCodec(&core.Codec{Name: core.CodecAAC, Channels: 1}, src) != nil || OutputCodec(nil, src) != nil {
		t.Fatal("invalid output accepted")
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

func autoAAC(src *core.Codec) *core.Codec {
	return OutputCodec(&core.Codec{Name: core.CodecAAC}, src)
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

	for _, rate := range []uint32{8000, 16000, 48000} {
		codec := &core.Codec{Name: core.CodecAAC, ClockRate: rate, PayloadType: 96}
		if !CanTranscode(codec, src) || Handler(codec, src, func(*rtp.Packet) {}) == nil {
			t.Fatalf("AAC backchannel without FMTP rejected: %v", codec)
		}
	}

	for _, invalid := range []*core.Codec{
		nil,
		{Name: core.CodecAAC},
		{Name: core.CodecAAC, ClockRate: 12345, PayloadType: 96},
		{Name: core.CodecAAC, ClockRate: 16000, Channels: 3, PayloadType: 96},
		{Name: core.CodecAAC, ClockRate: 16000, PayloadType: core.PayloadTypeRAW},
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
