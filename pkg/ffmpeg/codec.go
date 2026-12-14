package ffmpeg

import (
	"encoding/hex"
	"encoding/json"
	"strconv"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h265"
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
	name, kind := CodecName(c.Name), c.Kind()
	if name != "" {
		info["codec_name"] = name
	}
	if kind != "" {
		info["codec_type"] = kind
	}

	rate, channels := c.ClockRate, c.Channels
	if rate != 0 {
		rate = c.SampleRate()
	}

	switch name {
	case "h264":
		h264Info(c.FmtpLine, info)
	case "hevc":
		h265Info(c.FmtpLine, info)
	case "aac":
		if profile := aacProfile(c); profile != "" {
			info["profile"] = profile
		}
	case "pcm_alaw", "pcm_mulaw", "pcm_s16be", "pcm_s16le", "adpcm_g722":
		// A concrete PCM/G.711/G.722 track with zero channels means mono.
		if rate != 0 && channels == 0 {
			channels = 1
		}
	case "mp3":
		if c.ClockRate == 90000 {
			rate = 0 // MPA's RTP clock is not the audio sample rate.
		}
	}

	if kind == core.KindAudio {
		if rate != 0 {
			// FFprobe reports the sample rate as a JSON string.
			info["sample_rate"] = strconv.Itoa(int(rate))
		}
		if channels != 0 {
			info["channels"] = channels
		}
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
		return "adpcm_g722"
	case core.CodecPCM:
		return "pcm_s16be"
	case core.CodecPCML:
		return "pcm_s16le"
	case core.CodecAAC, core.CodecELD:
		return "aac"
	case core.CodecOpus:
		return "opus"
	case core.CodecVP8:
		return "vp8"
	case core.CodecVP9:
		return "vp9"
	case core.CodecAV1:
		return "av1"
	case core.CodecFLAC:
		return "flac"
	case core.CodecMP3:
		return "mp3"
	}
	return name
}

// The configuration describes the signaled AAC profile, not necessarily
// the decoded output format (SBR and PS can change the sample rate/channels).
func aacProfile(c *core.Codec) string {
	if c.Name == core.CodecELD {
		return "ELD"
	}

	if conf, err := hex.DecodeString(core.Between(c.FmtpLine, "config=", ";")); err == nil {
		if objType, _, _, _ := aac.DecodeConfig(conf); objType != 0 {
			return aacProfileName(objType)
		}
	}

	return ""
}

func aacProfileName(objType byte) string {
	switch objType {
	case aac.TypeAACMain:
		return "Main"
	case aac.TypeAACLC:
		return "LC"
	case 3:
		return "SSR"
	case 4:
		return "LTP"
	case 5:
		return "HE-AAC"
	case aac.TypeAACLD:
		return "LD"
	case 29:
		return "HE-AACv2"
	case aac.TypeAACELD:
		return "ELD"
	case 42:
		return "xHE-AAC"
	}
	return ""
}

func h264Info(fmtp string, info map[string]any) {
	sps, _ := h264.GetParameterSet(fmtp)
	if s := h264.DecodeSPS(sps); s != nil {
		w, h := s.Size()
		setVideoInfo(info, s.Profile(), s.Level(), w, h)
		if pixFmt := s.PixFmt(); pixFmt != "" {
			info["pix_fmt"] = pixFmt
		}
	}
}

func h265Info(fmtp string, info map[string]any) {
	_, sps, _ := h265.GetParameterSet(fmtp)
	if s := h265.DecodeSPS(sps); s != nil {
		w, h := s.Size()
		setVideoInfo(info, s.Profile(), s.Level(), w, h)
	}
}

func setVideoInfo(info map[string]any, profile string, level byte, w, h uint16) {
	if profile != "" {
		info["profile"] = profile
	}
	if level != 0 {
		info["level"] = level
	}
	if w != 0 && h != 0 {
		info["width"], info["height"] = w, h
	}
}
