package aac

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestLCCodecConfig(t *testing.T) {
	for _, rate := range sampleRates[:13] {
		for _, channels := range []byte{1, 2} {
			conf := EncodeConfig(TypeAACLC, rate, channels, false)
			codec := ConfigToCodec(conf)
			for _, pt := range []byte{core.PayloadTypeRAW, 96} {
				codec.PayloadType = pt
				if got := LCConfig(codec); !bytes.Equal(got, conf) {
					t.Fatalf("%s: config %x, want %x", codec, got, conf)
				}
			}
		}
	}

	for _, tt := range []struct {
		fmtp string
		want bool
	}{
		{FMTP + "1210", true},
		{"config=1210", true},
		{" MODE = aac-hbr ; CONFIG = 1210 ; sizeLength=13 ", true},
		{"config=1210;constantDuration=1024", true},
		{"config=1214", false},       // 960-sample frames
		{"config=121056e580", false}, // SBR
		{"config=1208", false},       // wrong channels
		{"config=1190", false},       // wrong sample rate
		{"config=1210;mode=AAC-lbr", false},
		{"config=1210;sizelength=6", false},
		{"config=1210;indexlength=0", false},
		{"config=1210;indexdeltalength=0", false},
		{"config=1210;ctsdeltalength=16", false},
		{"config=1210;constantduration=960", false},
		{"config=1210;maxdisplacement=1", false},
		{"config=12xx", false},
		{"config=12", false},
		{"", false},
	} {
		codec := &core.Codec{Name: core.CodecAAC, ClockRate: 44100, Channels: 2, PayloadType: 96, FmtpLine: tt.fmtp}
		if got := LCConfig(codec); (got != nil) != tt.want {
			t.Fatalf("%s: config %x, want supported=%v", tt.fmtp, got, tt.want)
		}
	}

	for _, profile := range []byte{TypeAACMain, TypeAACLD, TypeAACELD} {
		codec := ConfigToCodec(EncodeConfig(profile, 24000, 1, false))
		if LCConfig(codec) != nil {
			t.Fatalf("accepted AAC profile %d", profile)
		}
	}
	mono := ConfigToCodec(EncodeConfig(TypeAACLC, 16000, 1, false))
	mono.Channels = 0
	if LCConfig(mono) == nil || LCConfig(nil) != nil {
		t.Fatal("implicit mono or nil codec mishandled")
	}
}

func TestSameConfig(t *testing.T) {
	src := ConfigToCodec(EncodeConfig(TypeAACLC, 24000, 1, false))
	dst := src.Clone()
	dst.PayloadType = 97
	dst.FmtpLine = "config=1308"
	if !SameConfig(dst, src) {
		t.Fatal("equivalent AAC-LC configurations must match")
	}

	eld := ConfigToCodec(EncodeConfig(TypeAACELD, 24000, 1, false))
	if SameConfig(dst, eld) || SameConfig(eld, dst) {
		t.Fatal("different AAC profiles matched")
	}
	if !SameConfig(eld.Clone(), eld) {
		t.Fatal("identical unsupported AAC configuration must match")
	}

	dst.FmtpLine += ";sizelength=6"
	if SameConfig(dst, src) {
		t.Fatal("different RTP AU headers matched")
	}

	dst.FmtpLine = ""
	if !SameConfig(dst, src) {
		t.Fatal("AAC format filter must match")
	}
}
