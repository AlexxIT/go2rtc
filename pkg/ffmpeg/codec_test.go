package ffmpeg

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestCodecInfo(t *testing.T) {
	for _, tt := range []struct {
		name  string
		codec core.Codec
		want  string
	}{
		{"G722", core.Codec{Name: core.CodecG722, ClockRate: 8000}, `{"channels":1,"codec_name":"adpcm_g722","codec_type":"audio","sample_rate":"16000"}`},
		{"PCMA", core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, `{"channels":1,"codec_name":"pcm_alaw","codec_type":"audio","sample_rate":"8000"}`},
		{"PCMU", core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, `{"channels":1,"codec_name":"pcm_mulaw","codec_type":"audio","sample_rate":"8000"}`},
		{"PCM stereo", core.Codec{Name: core.CodecPCML, ClockRate: 48000, Channels: 2}, `{"channels":2,"codec_name":"pcm_s16le","codec_type":"audio","sample_rate":"48000"}`},
		{"PCM filter", core.Codec{Name: core.CodecPCM}, `{"codec_name":"pcm_s16be","codec_type":"audio"}`},
		{"MPA clock", core.Codec{Name: core.CodecMP3, ClockRate: 90000}, `{"codec_name":"mp3","codec_type":"audio"}`},
		{"Opus", core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}, `{"channels":2,"codec_name":"opus","codec_type":"audio","sample_rate":"48000"}`},
		{"AAC LC", core.Codec{Name: core.CodecAAC, ClockRate: 24000, Channels: 1, FmtpLine: "mode=AAC-hbr;config=1308;sizelength=13"}, `{"channels":1,"codec_name":"aac","codec_type":"audio","profile":"LC","sample_rate":"24000"}`},
		{"AAC LC mono", core.Codec{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=1408"}, `{"channels":1,"codec_name":"aac","codec_type":"audio","profile":"LC","sample_rate":"16000"}`},
		{"AAC ELD", core.Codec{Name: core.CodecAAC, ClockRate: 24000, Channels: 1, FmtpLine: "config=F8EC3000"}, `{"channels":1,"codec_name":"aac","codec_type":"audio","profile":"ELD","sample_rate":"24000"}`},
		{"legacy ELD", core.Codec{Name: core.CodecELD, ClockRate: 24000, Channels: 1}, `{"channels":1,"codec_name":"aac","codec_type":"audio","profile":"ELD","sample_rate":"24000"}`},
		{"HE-AAC", core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, FmtpLine: "config=2c0a8800"}, `{"channels":1,"codec_name":"aac","codec_type":"audio","profile":"HE-AAC","sample_rate":"16000"}`},
		{"HE-AACv2", core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 2, FmtpLine: "config=ec0a8800"}, `{"channels":2,"codec_name":"aac","codec_type":"audio","profile":"HE-AACv2","sample_rate":"16000"}`},
		{"AAC no config", core.Codec{Name: core.CodecAAC, ClockRate: 16000}, `{"channels":1,"codec_name":"aac","codec_type":"audio","sample_rate":"16000"}`},
		{"AAC bad config", core.Codec{Name: core.CodecAAC, FmtpLine: "config=f8ec"}, `{"codec_name":"aac","codec_type":"audio"}`},
		{"unknown AAC", core.Codec{Name: "AAC-5", ClockRate: 16000, Channels: 1, FmtpLine: "config=2c0a8800"}, `{"codec_name":"AAC-5"}`},
		{"unknown", core.Codec{Name: "G726-32", ClockRate: 8000}, `{"codec_name":"G726-32"}`},
		{"video clock", core.Codec{Name: core.CodecJPEG, ClockRate: 12345}, `{"codec_name":"mjpeg","codec_type":"video"}`},
		{"H264 SDP", core.Codec{Name: core.CodecH264, FmtpLine: "profile-level-id=42c01f"}, `{"codec_name":"h264","codec_type":"video"}`},
		{"H264 SPS", core.Codec{Name: core.CodecH264, FmtpLine: "sprop-parameter-sets=Z0LACtkChH5cBEAAAAMAQAAAAwCDxImS"}, `{"codec_name":"h264","codec_type":"video","height":120,"level":10,"pix_fmt":"yuv420p","profile":"Constrained Baseline","width":160}`},
		{"H264 10-bit", core.Codec{Name: core.CodecH264, FmtpLine: "sprop-parameter-sets=Z24ACqbNlChH5MBbIAAAAwAgAAADAEHiRLLA,aM48gA=="}, `{"codec_name":"h264","codec_type":"video","height":122,"level":10,"pix_fmt":"yuv420p10le","profile":"High 10","width":160}`},
		{"H265 SDP", core.Codec{Name: core.CodecH265, FmtpLine: "profile-id=2;level-id=123"}, `{"codec_name":"hevc","codec_type":"video"}`},
		{"H265 SPS", core.Codec{Name: core.CodecH265, FmtpLine: "sprop-sps=QgEBAWAAAAMAkAAAAwAAAwAeoBQgIHyZZWaSTK8BbAgAAAMACAAAAwAIQA=="}, `{"codec_name":"hevc","codec_type":"video","height":122,"level":30,"profile":"Main","width":160}`},
		{"H265 invalid SPS", core.Codec{Name: core.CodecH265, FmtpLine: "sprop-sps=Qg=="}, `{"codec_name":"hevc","codec_type":"video"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(CodecInfo(&tt.codec))
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Fatalf("CodecInfo() = %s, want %s", b, tt.want)
			}
		})
	}
}

func TestCodecName(t *testing.T) {
	for _, tt := range []struct{ name, want string }{
		{core.CodecH264, "h264"}, {core.CodecH265, "hevc"}, {core.CodecVP8, "vp8"},
		{core.CodecVP9, "vp9"}, {core.CodecAV1, "av1"}, {core.CodecJPEG, "mjpeg"},
		{core.CodecRAW, "rawvideo"}, {core.CodecPCMA, "pcm_alaw"}, {core.CodecPCMU, "pcm_mulaw"},
		{core.CodecAAC, "aac"}, {core.CodecELD, "aac"}, {core.CodecOpus, "opus"},
		{core.CodecG722, "adpcm_g722"}, {core.CodecMP3, "mp3"}, {core.CodecPCM, "pcm_s16be"},
		{core.CodecPCML, "pcm_s16le"}, {core.CodecFLAC, "flac"}, {"unknown", "unknown"}, {"AAC-5", "AAC-5"},
	} {
		if got := CodecName(tt.name); got != tt.want {
			t.Errorf("CodecName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}
