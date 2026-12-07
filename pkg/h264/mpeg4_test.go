package h264

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDecodeConfig(t *testing.T) {
	s := "01640033ffe1000c67640033ac1514a02800f19001000468ee3cb0"
	src, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	profile, sps, pps := DecodeConfig(src)
	if got := profile; got == nil {
		t.Fatalf("profile = %v, want non-nil", got)
	}
	if got := sps; got == nil {
		t.Fatalf("sps = %v, want non-nil", got)
	}
	if got := pps; got == nil {
		t.Fatalf("pps = %v, want non-nil", got)
	}

	dst := EncodeConfig(sps, pps)
	if want, got := src, dst; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("dst = %x, want %x", got, want)
	}
}

func TestDecodeConfigMissingPPSCount(t *testing.T) {
	for _, b := range [][]byte{
		{1, 0x42, 0, 0x1f, 0xff, 0xe0},
		{1, 0x42, 0, 0x1f, 0xff, 0xe1, 0, 1, 0x67},
	} {
		_, _, pps := DecodeConfig(b)
		if pps != nil {
			t.Fatal("unexpected PPS")
		}
	}
}
