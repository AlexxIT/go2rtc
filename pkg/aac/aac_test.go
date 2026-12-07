package aac

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestConfigToCodec(t *testing.T) {
	s := "profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=F8EC3000"
	s = core.Between(s, "config=", ";")
	src, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	codec := ConfigToCodec(src)
	if got := codec.Name; got != core.CodecAAC {
		t.Fatalf("codec.Name = %q, want %q", got, core.CodecAAC)
	}
	if got := codec.ClockRate; got != uint32(24000) {
		t.Fatalf("codec.ClockRate = %v, want %v", got, uint32(24000))
	}
	if got := codec.Channels; got != uint8(1) {
		t.Fatalf("codec.Channels = %v, want %v", got, uint8(1))
	}

	dst := EncodeConfig(TypeAACELD, 24000, 1, true)
	if want, got := src, dst; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("dst = %x, want %x", got, want)
	}
}

func TestEncodeConfig(t *testing.T) {
	conf := EncodeConfig(TypeAACLC, 48000, 1, false)
	if got := hex.EncodeToString(conf); got != "1188" {
		t.Fatalf("hex.EncodeToString(conf) = %q, want %q", got, "1188")
	}
	conf = EncodeConfig(TypeAACLC, 16000, 1, false)
	if got := hex.EncodeToString(conf); got != "1408" {
		t.Fatalf("hex.EncodeToString(conf) = %q, want %q", got, "1408")
	}
	conf = EncodeConfig(TypeAACLC, 8000, 1, false)
	if got := hex.EncodeToString(conf); got != "1588" {
		t.Fatalf("hex.EncodeToString(conf) = %q, want %q", got, "1588")
	}
}
