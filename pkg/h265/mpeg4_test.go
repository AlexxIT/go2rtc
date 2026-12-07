package h265

import (
	"bytes"
	"testing"
)

func TestDecodeConfigDropsMalformedInputSafely(t *testing.T) {
	for _, conf := range [][]byte{
		nil,
		{},
		make([]byte, 22),
		append(make([]byte, 23), 0, 1),
		append(append(make([]byte, 23), 0, 0, 1, 0, 2), 0x40),
	} {
		{
			DecodeConfig(conf)
		}
	}
}

func TestEncodeConfigRejectsInvalidNALUs(t *testing.T) {
	for _, nalus := range [][3][]byte{
		{},
		{{0x40}, {0x42, 1, 2, 3, 4}, {0x44}},
		{make([]byte, 0x10000), {0x42, 1, 2, 3, 4, 5}, {0x44}},
		{{0x40}, {0x42, 1, 2, 3, 4, 5}, make([]byte, 0x10000)},
	} {
		if got := EncodeConfig(nalus[0], nalus[1], nalus[2]); got != nil {
			t.Fatalf("EncodeConfig(nalus[0], nalus[1], nalus[2]) = %v, want nil", got)
		}
	}
}

func TestEncodeDecodeConfig(t *testing.T) {
	vps := []byte{0x40, 1, 2}
	sps := []byte{0x42, 1, 2, 3, 4, 5}
	pps := []byte{0x44, 1}

	profile, gotVPS, gotSPS, gotPPS := DecodeConfig(EncodeConfig(vps, sps, pps))
	if want, got := sps[3:6], profile; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("profile = %x, want %x", got, want)
	}
	if !(bytes.Equal(vps, gotVPS)) {
		t.Fatalf("bytes.Equal(vps, gotVPS) = false, want true")
	}
	if !(bytes.Equal(sps, gotSPS)) {
		t.Fatalf("bytes.Equal(sps, gotSPS) = false, want true")
	}
	if !(bytes.Equal(pps, gotPPS)) {
		t.Fatalf("bytes.Equal(pps, gotPPS) = false, want true")
	}
}

func TestEncodeConfigUsesFullNALULengths(t *testing.T) {
	vps := make([]byte, 0xFFFF)
	sps := make([]byte, 0xFFFF)
	pps := make([]byte, 0xFFFF)
	sps[0] = 0x42

	conf := EncodeConfig(vps, sps, pps)
	if got := len(conf); got != 23+5+len(vps)+5+len(sps)+5+len(pps) {
		t.Fatalf("len(conf) = %v, want %v", got, 23+5+len(vps)+5+len(sps)+5+len(pps))
	}
	_, gotVPS, gotSPS, gotPPS := DecodeConfig(conf)
	if got := len(gotVPS); got != len(vps) {
		t.Fatalf("len(gotVPS) = %v, want %v", got, len(vps))
	}
	if got := len(gotSPS); got != len(sps) {
		t.Fatalf("len(gotSPS) = %v, want %v", got, len(sps))
	}
	if got := len(gotPPS); got != len(pps) {
		t.Fatalf("len(gotPPS) = %v, want %v", got, len(pps))
	}
}
