package h264

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
)

const (
	NALUTypePFrame = 1 // Coded slice of a non-IDR picture
	NALUTypeIFrame = 5 // Coded slice of an IDR picture
	NALUTypeSEI    = 6 // Supplemental enhancement information (SEI)
	NALUTypeSPS    = 7 // Sequence parameter set
	NALUTypePPS    = 8 // Picture parameter set
	NALUTypeAUD    = 9 // Access unit delimiter
)

// NALUType returns 0xFF if the AVCC NAL unit header is missing.
func NALUType(b []byte) byte {
	if len(b) < 5 {
		return 0xFF
	}
	return b[4] & 0x1F
}

// IsKeyframe - check if any NALU in one AU is Keyframe
func IsKeyframe(b []byte) bool {
	for len(b) > 0 {
		size := annexb.AVCCNALUSize(b)
		if size == 0 {
			break
		}

		switch NALUType(b) {
		case NALUTypePFrame:
			return false
		case NALUTypeIFrame:
			return true
		}

		b = b[size:]
	}
	return false
}

func Join(ps, iframe []byte) []byte {
	b := make([]byte, len(ps)+len(iframe))
	i := copy(b, ps)
	copy(b[i:], iframe)
	return b
}

// https://developers.google.com/cast/docs/media
const (
	ProfileBaseline    = 0x42
	ProfileMain        = 0x4D
	ProfileHigh        = 0x64
	CapabilityBaseline = 0xE0
	CapabilityMain     = 0x40
)

// GetProfileLevelID - get profile from fmtp line
// Some devices won't play video with high level, so limit max profile and max level.
// And return some profile even if fmtp line is empty.
func GetProfileLevelID(fmtp string) string {
	// avc1.640029 - H.264 high 4.1 (Chromecast 1st and 2nd Gen)
	profile := byte(ProfileHigh)
	capab := byte(0)
	level := byte(41)

	if fmtp != "" {
		var conf []byte
		// some cameras has wrong profile-level-id
		// https://github.com/AlexxIT/go2rtc/issues/155
		if s := core.Between(fmtp, "sprop-parameter-sets=", ","); s != "" {
			sps, _ := base64.StdEncoding.DecodeString(s)
			if sps = trimStartCode(sps); len(sps) >= 4 {
				conf = sps[1:4]
			}
		} else if s = core.Between(fmtp, "profile-level-id=", ";"); s != "" {
			conf, _ = hex.DecodeString(s)
		}

		if len(conf) == 3 {
			// sanitize profile, capab and level to supported values
			switch conf[0] {
			case ProfileBaseline, ProfileMain:
				profile = conf[0]
			}
			switch conf[1] {
			case CapabilityBaseline, CapabilityMain:
				capab = conf[1]
			}
			switch conf[2] {
			case 30, 31, 40:
				level = conf[2]
			}
		}
	}

	return fmt.Sprintf("%02X%02X%02X", profile, capab, level)
}

func GetParameterSet(fmtp string) (sps, pps []byte) {
	if fmtp == "" {
		return
	}

	s := core.Between(fmtp, "sprop-parameter-sets=", ";")
	if s == "" {
		return
	}

	// An SDP can carry the SPS before the PPS is available.
	a, b, _ := strings.Cut(s, ",")
	sps, _ = base64.StdEncoding.DecodeString(a)
	pps, _ = base64.StdEncoding.DecodeString(b)

	// some cameras put an Annex B start code before each parameter set
	// https://github.com/AlexxIT/go2rtc/issues/2729
	return trimStartCode(sps), trimStartCode(pps)
}

func trimStartCode(b []byte) []byte {
	// Minimal SPS - 6 bytes, PPS - 3 bytes, so ">= 4" is safe check.
	if len(b) >= 4 && b[0] == 0 && b[1] == 0 {
		if b[2] == 1 {
			return b[3:]
		}
		if b[2] == 0 && b[3] == 1 {
			return b[4:]
		}
	}
	return b
}

// GetFmtpLine builds an fmtp line from the parameter sets in an AVCC payload.
func GetFmtpLine(avc []byte) string {
	s := "packetization-mode=1"

	for len(avc) >= 5 {
		size := int(binary.BigEndian.Uint32(avc))
		if size <= 0 || size > len(avc)-4 {
			break
		}

		switch NALUType(avc) {
		case NALUTypeSPS:
			if size >= 4 {
				s += ";profile-level-id=" + hex.EncodeToString(avc[5:8])
				s += ";sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(avc[4:4+size])
			}
		case NALUTypePPS:
			s += "," + base64.StdEncoding.EncodeToString(avc[4:4+size])
		}

		avc = avc[4+size:]
	}
	return s
}
