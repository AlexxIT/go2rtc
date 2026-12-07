package h264

import (
	"encoding/hex"
	"testing"
)

func TestGetProfileLevelID(t *testing.T) {
	// OpenIPC https://github.com/OpenIPC
	s := "profile-level-id=0033e7; packetization-mode=1; "
	profile := GetProfileLevelID(s)
	if got := profile; got != "640029" {
		t.Fatalf("profile = %q, want %q", got, "640029")
	}

	// Eufy T8400 https://github.com/AlexxIT/go2rtc/issues/155
	s = "packetization-mode=1;profile-level-id=276400"
	profile = GetProfileLevelID(s)
	if got := profile; got != "640029" {
		t.Fatalf("profile = %q, want %q", got, "640029")
	}
}

func TestGetParameterSetStartCode(t *testing.T) {
	// HiSilicon camera with Annex B start codes inside sprop-parameter-sets
	// https://github.com/AlexxIT/go2rtc/issues/2729
	s := "packetization-mode=1;sprop-parameter-sets=AAAAASdNADPnQGQc01AQEB8AAAMAAQAAAwAZNoAlgOF//wKA,AAAAASjuPIA="

	sps, pps := GetParameterSet(s)
	if got := sps[0] & 0x1F; got != byte(NALUTypeSPS) {
		t.Fatalf("sps[0]&0x1F = %v, want %v", got, byte(NALUTypeSPS))
	}
	if got := hex.EncodeToString(pps); got != "28ee3c80" {
		t.Fatalf("hex.EncodeToString(pps) = %q, want %q", got, "28ee3c80")
	}

	info := DecodeSPS(sps)
	if got := info.Width(); got != uint16(800) {
		t.Fatalf("info.Width() = %v, want %v", got, uint16(800))
	}
	if got := info.Height(); got != uint16(448) {
		t.Fatalf("info.Height() = %v, want %v", got, uint16(448))
	}

	if got := GetProfileLevelID(s); got != "4D0029" {
		t.Fatalf("GetProfileLevelID(s) = %q, want %q", got, "4D0029")
	}
}

func TestGetFmtpLine(t *testing.T) {
	sps := []byte{0x67, 0x64, 0, 0x1f, 0xac, 0x24}
	pps := []byte{0x68, 0xee, 0x32, 0xc8, 0xb0}
	const mode = "packetization-mode=1"
	const withSPS = mode + ";profile-level-id=64001f;sprop-parameter-sets=Z2QAH6wk"
	const withPair = withSPS + ",aO4yyLA="

	for _, test := range []struct {
		name string
		avc  []byte
		want string
	}{
		{"empty", nil, mode},
		{"short length prefix", []byte{0, 0, 0}, mode},
		{"zero length", []byte{0, 0, 0, 0, NALUTypeSPS}, mode},
		{"oversized length", []byte{0xff, 0xff, 0xff, 0xff, NALUTypeSPS}, mode},
		{"short SPS", JoinNALU(sps[:3]), mode},
		{"short SPS followed by valid pair", JoinNALU(sps[:3], sps, pps), withPair},
		{"SPS followed by truncated PPS", append(JoinNALU(sps), 0, 0, 0, 5, NALUTypePPS), withSPS},
		{"SPS and PPS followed by IDR", JoinNALU(sps, pps, []byte{NALUTypeIFrame}), withPair},
	} {
		t.Run(test.name, func(t *testing.T) {
			if want, got := test.want, GetFmtpLine(test.avc); got != want {
				t.Fatalf("GetFmtpLine(test.avc) = %q, want %q", got, want)
			}
		})
	}
}

func TestNALUTypeShortPayload(t *testing.T) {
	for size := range 5 {
		if got := NALUType(make([]byte, size)); got != byte(0xFF) {
			t.Fatalf("NALUType(make([]byte, size)) = %v, want %v", got, byte(0xFF))
		}
	}
}
