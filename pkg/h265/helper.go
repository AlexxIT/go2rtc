package h265

import (
	"encoding/base64"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
)

const (
	NALUTypePFrame    = 1
	NALUTypeIFrame    = 19
	NALUTypeIFrame2   = 20
	NALUTypeIFrame3   = 21
	NALUTypeVPS       = 32
	NALUTypeSPS       = 33
	NALUTypePPS       = 34
	NALUTypePrefixSEI = 39
	NALUTypeSuffixSEI = 40
	NALUTypeFU        = 49
)

// NALUType returns 0xFF if the AVCC NAL unit header is missing.
func NALUType(b []byte) byte {
	if len(b) < 4+h265NaluHeaderSize {
		return 0xFF
	}
	return (b[4] >> 1) & 0x3F
}

func IsKeyframe(b []byte) bool {
	for len(b) > 0 {
		size := annexb.AVCCNALUSize(b)
		if size == 0 {
			break
		}

		switch NALUType(b) {
		case NALUTypePFrame:
			return false
		case NALUTypeIFrame, NALUTypeIFrame2, NALUTypeIFrame3:
			return true
		}

		b = b[size:]
	}
	return false
}

func Types(data []byte) []byte {
	var types []byte
	for len(data) > 0 {
		size := annexb.AVCCNALUSize(data)
		if size == 0 {
			break
		}
		types = append(types, NALUType(data))
		data = data[size:]
	}
	return types
}

func GetParameterSet(fmtp string) (vps, sps, pps []byte) {
	if fmtp == "" {
		return
	}

	s := core.Between(fmtp, "sprop-vps=", ";")
	vps, _ = base64.StdEncoding.DecodeString(s)

	s = core.Between(fmtp, "sprop-sps=", ";")
	sps, _ = base64.StdEncoding.DecodeString(s)

	s = core.Between(fmtp, "sprop-pps=", ";")
	pps, _ = base64.StdEncoding.DecodeString(s)

	// some cameras put an Annex B start code before each parameter set
	// https://github.com/AlexxIT/go2rtc/issues/2729
	return core.TrimStartCode(vps), core.TrimStartCode(sps), core.TrimStartCode(pps)
}
