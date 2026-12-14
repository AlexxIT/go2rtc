package ffmpeg

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// MarshalCodec returns FFprobe-like JSON metadata without invoking Codec.MarshalJSON.
func MarshalCodec(c *core.Codec) ([]byte, error) {
	return json.Marshal(CodecInfo(c))
}

// CodecInfo returns FFprobe-like metadata for the stream diagnostics API.
func CodecInfo(c *core.Codec) map[string]any {
	if c == nil {
		return nil
	}

	info := map[string]any{}
	if name := CodecName(c.Name); name != "" {
		info["codec_name"] = name
		info["codec_type"] = c.Kind()
	}
	if c.Name == core.CodecH264 {
		if profile, level := decodeH264(c.FmtpLine); profile != "" {
			info["profile"] = profile
			info["level"] = level
		}
	}
	if c.ClockRate != 0 && c.ClockRate != 90000 {
		info["sample_rate"] = c.SampleRate()
	}
	if c.Channels > 0 {
		info["channels"] = c.Channels
	}
	return info
}

func CodecName(name string) string {
	switch name {
	case core.CodecH264:
		return "h264"
	case core.CodecH265:
		return "hevc"
	case core.CodecJPEG:
		return "mjpeg"
	case core.CodecRAW:
		return "rawvideo"
	case core.CodecPCMA:
		return "pcm_alaw"
	case core.CodecPCMU:
		return "pcm_mulaw"
	case core.CodecG722:
		return "g722"
	case core.CodecPCM:
		return "pcm_s16be"
	case core.CodecPCML:
		return "pcm_s16le"
	case core.CodecAAC:
		return "aac"
	case core.CodecOpus:
		return "opus"
	case core.CodecVP8:
		return "vp8"
	case core.CodecVP9:
		return "vp9"
	case core.CodecAV1:
		return "av1"
	case core.CodecELD:
		return "aac/eld"
	case core.CodecFLAC:
		return "flac"
	case core.CodecMP3:
		return "mp3"
	}
	return name
}

func decodeH264(fmtp string) (profile string, level byte) {
	if ps := core.Between(fmtp, "sprop-parameter-sets=", ","); ps != "" {
		if sps, _ := base64.StdEncoding.DecodeString(ps); len(sps) >= 4 {
			switch sps[1] {
			case 0x42:
				profile = "Baseline"
			case 0x4D:
				profile = "Main"
			case 0x58:
				profile = "Extended"
			case 0x64:
				profile = "High"
			default:
				profile = fmt.Sprintf("0x%02X", sps[1])
			}

			level = sps[3]
		}
	}
	return
}
