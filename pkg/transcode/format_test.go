package transcode

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestCanTranscode(t *testing.T) {
	mono := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	stereo := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, Channels: 2}
	g711 := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}
	// Mono conversion, downmixing and stereo conversion at the same
	// sample rate are supported.
	if !CanTranscode(g711, mono) || !CanTranscode(g711, stereo) || !CanTranscode(stereo, stereo) ||
		!CanTranscode(&core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 2}, stereo) {
		t.Fatal("valid format rejected")
	}
	if CanTranscode(mono, nil) || CanTranscode(&core.Codec{Name: core.CodecPCM}, mono) ||
		CanTranscode(&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 2}, stereo) {
		t.Fatal("invalid or lossy multichannel conversion accepted")
	}
	// SDP may omit the mono channel count. It is not a different format.
	if !SameFormat(g711, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}) {
		t.Fatal("implicit and explicit mono must match")
	}
}

func TestCanTranscodeLimits(t *testing.T) {
	valid := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, Channels: 2}
	mono := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	if !CanTranscode(mono, valid) || !CanTranscode(valid, mono) {
		t.Fatal("48 kHz stereo must be accepted")
	}
	// Apply the same limits to the input and output formats.
	for _, invalid := range []*core.Codec{
		{Name: core.CodecPCM, ClockRate: 48001},
		{Name: core.CodecPCM, ClockRate: 48000, Channels: 3},
		{Name: core.CodecPCM},
		{Name: core.CodecOpus, ClockRate: 48000},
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
