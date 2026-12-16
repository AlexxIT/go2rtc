package aac

import (
	"encoding/hex"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/bits"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

// SameConfig compares the AAC configuration of codecs with matching sample
// rates and channel counts. Missing FMTP on concrete RTP output assumes AAC-LC
// when the source configuration is known.
func SameConfig(dst, src *core.Codec) bool {
	// Preserve passthrough for identical configurations, including profiles
	// that the native codec does not support.
	if dst.FmtpLine == src.FmtpLine {
		return true
	}

	// A raw output or an unspecified rate is a format filter. A concrete
	// RTP destination without FMTP assumes AAC-LC/AAC-hbr, as the encoder does.
	if dst.FmtpLine == "" {
		return !dst.IsRTP() || dst.ClockRate == 0 || LCConfig(src) != nil
	}

	// Supported LC configurations may use different ASC representations or
	// omit default RTP parameters without changing the audio format.
	return LCConfig(dst) != nil && LCConfig(src) != nil
}

// LCConfig returns the supported AudioSpecificConfig, or nil if the codec
// cannot be decoded. Negotiation uses the same validation as NewDecoder.
func LCConfig(codec *core.Codec) []byte {
	if codec == nil || codec.Name != core.CodecAAC {
		return nil
	}

	var conf []byte
	for _, param := range strings.Split(codec.FmtpLine, ";") {
		key, value, ok := strings.Cut(param, "=")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if key == "config" {
			var err error
			conf, err = hex.DecodeString(value)
			if err != nil {
				return nil
			}
		} else if codec.IsRTP() && !validLCParam(key, value) {
			return nil
		}
	}

	rate, channels, err := parseLCConfig(conf)
	if err != nil || sampleRates[rate] != codec.ClockRate || channels != int(max(codec.Channels, 1)) {
		return nil
	}
	return conf
}

// RTPDepay supports AAC-hbr with 16-bit AU headers and no extra fields.
// Missing parameters retain the depayloader's existing defaults.
func validLCParam(key, value string) bool {
	switch key {
	case "mode":
		return strings.EqualFold(value, "AAC-hbr")
	case "sizelength":
		return value == "13"
	case "indexlength", "indexdeltalength":
		return value == "3"
	case "constantduration":
		return value == "1024"
	case "ctsdeltalength", "dtsdeltalength", "randomaccessindication", "streamstateindication", "auxiliarydatasizelength",
		"constantsize", "maxdisplacement", "de-interleavebuffersize":
		return value == "0"
	}
	return true
}

func parseLCConfig(conf []byte) (int, int, error) {
	r := bits.NewReader(conf)
	if r.ReadBits8(5) != TypeAACLC {
		if r.EOF {
			return 0, 0, errLCData
		}
		return 0, 0, errLCUnsupported
	}
	rate := int(r.ReadBits8(4))
	if rate == 15 {
		hz := r.ReadBits(24)
		rate = -1
		for i := 0; i < 13; i++ {
			if sampleRates[i] == hz {
				rate = i
				break
			}
		}
	}
	channels := int(r.ReadBits8(4))
	if r.EOF {
		return 0, 0, errLCData
	}
	if rate < 0 || rate >= 13 || channels < 1 || channels > 2 {
		return 0, 0, errLCUnsupported
	}
	// GASpecificConfig: frameLengthFlag, dependsOnCoreCoder, extensionFlag.
	if r.ReadBits8(2) != 0 {
		return 0, 0, errLCUnsupported
	}
	if r.ReadBit() != 0 && r.ReadBit() != 0 { // extensionFlag, extensionFlag3
		return 0, 0, errLCUnsupported
	}
	if r.EOF {
		return 0, 0, errLCData
	}
	// Explicit SBR/PS is rejected above; reject implicit signaling in ASC too.
	if lcRemaining(r) >= 16 && r.ReadBits(11) == 0x2b7 {
		if r.ReadBits8(5) != 5 || r.ReadBit() != 0 {
			return 0, 0, errLCUnsupported
		}
		if r.EOF {
			return 0, 0, errLCData
		}
	}
	return rate, channels, nil
}
