package ffmpeg

import (
	"errors"
	"maps"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/ffmpeg"
)

func TestParseArgsFile(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[FILE] all tracks will be copied without transcoding codecs",
			source: "/media/bbb.mp4",
			expect: `ffmpeg -hide_banner -re -i /media/bbb.mp4 -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] video will be transcoded to H264, audio will be skipped",
			source: "/media/bbb.mp4#video=h264",
			expect: `ffmpeg -hide_banner -re -i /media/bbb.mp4 -c:v libx264 -g 50 -profile:v high -level:v 4.1 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] video will be copied, audio will be transcoded to pcmu",
			source: "/media/bbb.mp4#video=copy#audio=pcmu",
			expect: `ffmpeg -hide_banner -re -i /media/bbb.mp4 -c:v copy -c:a pcm_mulaw -ar:a 8000 -ac:a 1 -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] video will be transcoded to H265 and rotate 270º, audio will be skipped",
			source: "/media/bbb.mp4#video=h265#rotate=-90",
			expect: `ffmpeg -hide_banner -re -i /media/bbb.mp4 -c:v libx265 -g 50 -profile:v main -x265-params level=5.1:high-tier=0 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -vf "transpose=2" -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] video will be output for MJPEG to pipe, audio will be skipped",
			source: "/media/bbb.mp4#video=mjpeg",
			expect: `ffmpeg -hide_banner -re -i /media/bbb.mp4 -c:v mjpeg -an -f nut -write_index 0 -`,
		},
		{
			name:   "https://github.com/AlexxIT/go2rtc/issues/509",
			source: "ffmpeg:test.mp4#raw=-ss 00:00:20",
			expect: `ffmpeg -hide_banner -re -i ffmpeg:test.mp4 -ss 00:00:20 -c copy -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsDevice(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("dshow device input is only built on Windows")
	}

	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[DEVICE] video will be output for MJPEG to pipe, with size 1920x1080",
			source: "device?video=0&video_size=1920x1080",
			expect: `ffmpeg -hide_banner -f dshow -video_size 1920x1080 -i "video=0" -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[DEVICE] video will be transcoded to H265 with framerate 20, audio will be skipped",
			source: "device?video=0&framerate=20#video=h265",
			expect: `ffmpeg -hide_banner -f dshow -framerate 20 -i "video=0" -c:v libx265 -g 50 -profile:v main -x265-params level=5.1:high-tier=0 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -f nut -write_index 0 -`,
		},
		{
			name:   "[DEVICE] video/audio",
			source: "device?video=FaceTime HD Camera&audio=Microphone (High Definition Audio Device)",
			expect: `ffmpeg -hide_banner -f dshow -i "video=FaceTime HD Camera:audio=Microphone (High Definition Audio Device)" -c copy -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsIpCam(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[HTTP] video will be copied",
			source: "http://example.com",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i http://example.com -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[HTTP-MJPEG] video will be transcoded to H264",
			source: "http://example.com#video=h264",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i http://example.com -c:v libx264 -g 50 -profile:v high -level:v 4.1 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -f nut -write_index 0 -`,
		},
		{
			name:   "[HLS] video will be copied, audio will be skipped",
			source: "https://example.com#video=copy",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i https://example.com -c:v copy -an -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] video will be copied without transcoding codecs",
			source: "rtsp://example.com",
			expect: `ffmpeg -hide_banner -allowed_media_types video+audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] video with resize to 1280x720, should be transcoded, so select H265",
			source: "rtsp://example.com#video=h265#width=1280#height=720",
			expect: `ffmpeg -hide_banner -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v libx265 -g 50 -profile:v main -x265-params level=5.1:high-tier=0 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -vf "scale=1280:720" -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] video will be copied, changing RTSP transport from TCP to UDP+TCP",
			source: "rtsp://example.com#input=rtsp/udp",
			expect: `ffmpeg -hide_banner -allowed_media_types video+audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -i rtsp://example.com -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[RTMP] video will be copied, changing RTSP transport from TCP to UDP+TCP",
			source: "rtmp://example.com#input=rtsp/udp",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -i rtmp://example.com -c copy -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] custom timeout",
			source: "rtsp://example.com#timeout=10",
			expect: `ffmpeg -hide_banner -allowed_media_types video+audio -fflags nobuffer -flags low_delay -timeout 10000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c copy -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsAudio(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[AUDIO] audio will be transcoded to AAC, video will be skipped",
			source: "rtsp://example.com#audio=aac",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a aac -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to AAC/16000, video will be skipped",
			source: "rtsp://example.com#audio=aac/16000",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a aac -ar:a 16000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to OPUS, video will be skipped",
			source: "rtsp://example.com#audio=opus",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a libopus -application:a lowdelay -min_comp 0 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMU, video will be skipped",
			source: "rtsp://example.com#audio=pcmu",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_mulaw -ar:a 8000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMU/16000, video will be skipped",
			source: "rtsp://example.com#audio=pcmu/16000",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_mulaw -ar:a 16000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMU/48000, video will be skipped",
			source: "rtsp://example.com#audio=pcmu/48000",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_mulaw -ar:a 48000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMA, video will be skipped",
			source: "rtsp://example.com#audio=pcma",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_alaw -ar:a 8000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMA/16000, video will be skipped",
			source: "rtsp://example.com#audio=pcma/16000",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_alaw -ar:a 16000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
		{
			name:   "[AUDIO] audio will be transcoded to PCMA/48000, video will be skipped",
			source: "rtsp://example.com#audio=pcma/48000",
			expect: `ffmpeg -hide_banner -allowed_media_types audio -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:a pcm_alaw -ar:a 48000 -ac:a 1 -vn -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsStreamName(t *testing.T) {
	mockRTSPLocation(t)

	// Home Assistant Nest creates names like "nest_enterprises%2Fproject%2Fdevices%2Fcamera"
	for _, name := range []string{"test%2Fcamera", "test/camera"} {
		if _, err := streams.New(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { streams.Delete(name) })

		args := parseArgs(name + "#audio=opus#input=rtsp")
		i := strings.Index(args.Input, "rtsp://")
		if i <= 0 {
			t.Fatalf("RTSP input not found: %s", args.Input)
		}

		u, err := url.Parse(strings.Fields(args.Input[i:])[0])
		if err != nil {
			t.Fatal(err)
		}
		if got, want := u.Host, "127.0.0.1:18554"; got != want {
			t.Fatalf("host = %q, want %q", got, want)
		}
		if got, want := u.Query().Get("source"), "ffmpeg:"+name+"#audio=opus#input=rtsp"; got != want {
			t.Fatalf("source = %q, want %q", got, want)
		}
		if got, want := u.Path, "/"+name; got != want {
			t.Fatalf("path = %q, want %q", got, want)
		}
	}
}

func TestParseArgsHwVaapi(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[HTTP-MJPEG] video will be transcoded to H264",
			source: "http:///example.com#video=h264#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_vaapi -g 50 -bf 0 -profile:v high -level:v 4.1 -sei:v 0 -an -vf "format=vaapi|nv12,hwupload,scale_vaapi=out_color_matrix=bt709:out_range=tv:format=nv12" -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] video with rotation, should be transcoded, so select H264",
			source: "rtsp://example.com#video=h264#rotate=180#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_vaapi -g 50 -bf 0 -profile:v high -level:v 4.1 -sei:v 0 -an -vf "format=vaapi|nv12,hwupload,transpose_vaapi=4,scale_vaapi=out_color_matrix=bt709:out_range=tv:format=nv12" -f nut -write_index 0 -`,
		},
		{
			name:   "[RTSP] video with resize to 1280x720, should be transcoded, so select H265",
			source: "rtsp://example.com#video=h265#width=1280#height=720#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v hevc_vaapi -g 50 -bf 0 -profile:v main -level:v 5.1 -sei:v 0 -an -vf "format=vaapi|nv12,hwupload,scale_vaapi=1280:720" -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] video will be output for MJPEG to pipe, audio will be skipped",
			source: "/media/bbb.mp4#video=mjpeg#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -re -i /media/bbb.mp4 -c:v mjpeg_vaapi -an -vf "format=vaapi|nv12,hwupload" -f nut -write_index 0 -`,
		},
		{
			name:   "[VIRTUAL] raw video with size 1920x1080 will be transcoded to H265",
			source: "virtual?video=testsrc2&size=1920x1080#video=h265#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -re -f lavfi -i testsrc2=size=1920x1080 -c:v hevc_vaapi -g 50 -bf 0 -profile:v main -level:v 5.1 -sei:v 0 -an -vf "format=vaapi|nv12,hwupload" -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsHwV4l2m2m(t *testing.T) {
	// [HTTP-MJPEG] video will be transcoded to H264
	args := parseArgs("http:///example.com#video=h264#hardware=v4l2m2m")
	if got, want := args.String(), `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_v4l2m2m -g 50 -bf 0 -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with rotation, should be transcoded, so select H264
	args = parseArgs("rtsp://example.com#video=h264#rotate=180#hardware=v4l2m2m")
	if got, want := args.String(), `ffmpeg -hide_banner -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_v4l2m2m -g 50 -bf 0 -an -vf "transpose=1,transpose=1" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with resize to 1280x720, should be transcoded, so select H265
	args = parseArgs("rtsp://example.com#video=h265#width=1280#height=720#hardware=v4l2m2m")
	if got, want := args.String(), `ffmpeg -hide_banner -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v hevc_v4l2m2m -g 50 -bf 0 -an -vf "scale=1280:720" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [VIRTUAL] raw video with size 1920x1080 will be transcoded to H265
	args = parseArgs("virtual?video=testsrc2&size=1920x1080#video=h265#hardware=v4l2m2m")
	if got, want := args.String(), `ffmpeg -hide_banner -re -f lavfi -i testsrc2=size=1920x1080 -c:v hevc_v4l2m2m -g 50 -bf 0 -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestParseArgsHwRKMPP(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[FILE] transcoding to H264",
			source: "bbb.mp4#video=h264#hardware=rkmpp",
			expect: `ffmpeg -hide_banner -hwaccel rkmpp -hwaccel_output_format drm_prime -afbc rga -re -i bbb.mp4 -c:v h264_rkmpp -g 50 -bf 0 -profile:v high -level:v 4.1 -an -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] transcoding with rotation",
			source: "bbb.mp4#video=h264#rotate=180#hardware=rkmpp",
			expect: `ffmpeg -hide_banner -hwaccel rkmpp -hwaccel_output_format drm_prime -afbc rga -re -i bbb.mp4 -c:v h264_rkmpp -g 50 -bf 0 -profile:v high -level:v 4.1 -an -vf "format=drm_prime|nv12,hwupload,vpp_rkrga=transpose=4" -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] transcoding with scaling",
			source: "bbb.mp4#video=h264#height=320#hardware=rkmpp",
			expect: `ffmpeg -hide_banner -hwaccel rkmpp -hwaccel_output_format drm_prime -afbc rga -re -i bbb.mp4 -c:v h264_rkmpp -g 50 -bf 0 -profile:v high -level:v 4.1 -an -vf "format=drm_prime|nv12,hwupload,scale_rkrga=-1:320:force_original_aspect_ratio=0" -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsHwMediaCodec(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			name:   "[RTSP] transcoding to H264",
			source: "rtsp://example.com#video=h264#hardware=mediacodec",
			expect: `ffmpeg -hide_banner -hwaccel mediacodec -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_mediacodec -g 50 -bf 0 -pix_fmt:v nv12 -an -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] transcoding to H265 with scaling",
			source: "bbb.mp4#video=h265#height=720#hardware=mediacodec",
			expect: `ffmpeg -hide_banner -hwaccel mediacodec -re -i bbb.mp4 -c:v hevc_mediacodec -g 50 -bf 0 -pix_fmt:v nv12 -an -vf "scale=-1:720" -f nut -write_index 0 -`,
		},
		{
			name:   "[FILE] MJPEG stays in software",
			source: "bbb.mp4#video=mjpeg#hardware=mediacodec",
			expect: `ffmpeg -hide_banner -re -i bbb.mp4 -c:v mjpeg -an -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsHwCuda(t *testing.T) {
	// [HTTP-MJPEG] video will be transcoded to H264
	args := parseArgs("http:///example.com#video=h264#hardware=cuda")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel cuda -hwaccel_output_format cuda -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_nvenc -g 50 -bf 0 -profile:v high -level:v auto -preset:v p2 -tune:v ll -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with rotation, should be transcoded, so select H264
	args = parseArgs("rtsp://example.com#video=h264#rotate=180#hardware=cuda")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel cuda -hwaccel_output_format nv12 -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_nvenc -g 50 -bf 0 -profile:v high -level:v auto -preset:v p2 -tune:v ll -an -vf "transpose=1,transpose=1,hwupload" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with resize to 1280x720, should be transcoded, so select H265
	args = parseArgs("rtsp://example.com#video=h265#width=1280#height=720#hardware=cuda")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel cuda -hwaccel_output_format cuda -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v hevc_nvenc -g 50 -bf 0 -profile:v main -level:v auto -an -vf "scale_cuda=1280:720" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [VIRTUAL] raw video with size 1920x1080 will be transcoded to H265
	args = parseArgs("virtual?video=testsrc2&size=1920x1080#video=h265#hardware=cuda")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel cuda -hwaccel_output_format cuda -re -f lavfi -i testsrc2=size=1920x1080 -c:v hevc_nvenc -g 50 -bf 0 -profile:v main -level:v auto -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestParseArgsHwDxva2(t *testing.T) {
	// [HTTP-MJPEG] video will be transcoded to H264
	args := parseArgs("http:///example.com#video=h264#hardware=dxva2")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel dxva2 -hwaccel_output_format dxva2_vld -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_qsv -g 50 -bf 0 -profile:v high -level:v 4.1 -async_depth:v 1 -an -vf "hwmap=derive_device=qsv,format=qsv" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with rotation, should be transcoded, so select H264
	args = parseArgs("rtsp://example.com#video=h264#rotate=180#hardware=dxva2")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel dxva2 -hwaccel_output_format dxva2_vld -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_qsv -g 50 -bf 0 -profile:v high -level:v 4.1 -async_depth:v 1 -an -vf "hwmap=derive_device=qsv,format=qsv,transpose=1,transpose=1" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with resize to 1280x720, should be transcoded, so select H265
	args = parseArgs("rtsp://example.com#video=h265#width=1280#height=720#hardware=dxva2")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel dxva2 -hwaccel_output_format dxva2_vld -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v hevc_qsv -g 50 -bf 0 -profile:v main -level:v 5.1 -async_depth:v 1 -an -vf "hwmap=derive_device=qsv,format=qsv,scale_qsv=1280:720" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [FILE] video will be output for MJPEG to pipe, audio will be skipped
	args = parseArgs("/media/bbb.mp4#video=mjpeg#hardware=dxva2")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel dxva2 -hwaccel_output_format dxva2_vld -re -i /media/bbb.mp4 -c:v mjpeg_qsv -an -vf "hwmap=derive_device=qsv,format=qsv" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [VIRTUAL] raw video with size 1920x1080 will be transcoded to H265
	args = parseArgs("virtual?video=testsrc2&size=1920x1080#video=h265#hardware=dxva2")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel dxva2 -hwaccel_output_format dxva2_vld -re -f lavfi -i testsrc2=size=1920x1080 -c:v hevc_qsv -g 50 -bf 0 -profile:v main -level:v 5.1 -async_depth:v 1 -an -vf "hwmap=derive_device=qsv,format=qsv" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestParseArgsHwVideotoolbox(t *testing.T) {
	// [HTTP-MJPEG] video will be transcoded to H264
	args := parseArgs("http:///example.com#video=h264#hardware=videotoolbox")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel videotoolbox -hwaccel_output_format videotoolbox_vld -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_videotoolbox -g 50 -bf 0 -profile:v high -level:v 4.1 -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with rotation, should be transcoded, so select H264
	args = parseArgs("rtsp://example.com#video=h264#rotate=180#hardware=videotoolbox")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel videotoolbox -hwaccel_output_format videotoolbox_vld -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v h264_videotoolbox -g 50 -bf 0 -profile:v high -level:v 4.1 -an -vf "transpose=1,transpose=1" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [RTSP] video with resize to 1280x720, should be transcoded, so select H265
	args = parseArgs("rtsp://example.com#video=h265#width=1280#height=720#hardware=videotoolbox")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel videotoolbox -hwaccel_output_format videotoolbox_vld -allowed_media_types video -fflags nobuffer -flags low_delay -timeout 5000000 -user_agent go2rtc/ffmpeg -rtsp_flags prefer_tcp -i rtsp://example.com -c:v hevc_videotoolbox -g 50 -bf 0 -profile:v main -level:v 5.1 -an -vf "scale=1280:720" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	// [VIRTUAL] raw video with size 1920x1080 will be transcoded to H265
	args = parseArgs("virtual?video=testsrc2&size=1920x1080#video=h265#hardware=videotoolbox")
	if got, want := args.String(), `ffmpeg -hide_banner -hwaccel videotoolbox -hwaccel_output_format videotoolbox_vld -re -f lavfi -i testsrc2=size=1920x1080 -c:v hevc_videotoolbox -g 50 -bf 0 -profile:v main -level:v 5.1 -an -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestDeckLink(t *testing.T) {
	args := parseArgs(`DeckLink SDI (2)#video=h264#hardware=vaapi#input=-format_code Hp29 -f decklink -i "{input}"`)
	if got, want := args.String(), `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -format_code Hp29 -f decklink -i "DeckLink SDI (2)" -c:v h264_vaapi -g 50 -bf 0 -profile:v high -level:v 4.1 -sei:v 0 -an -vf "format=vaapi|nv12,hwupload,scale_vaapi=out_color_matrix=bt709:out_range=tv:format=nv12" -f nut -write_index 0 -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestDrawText(t *testing.T) {
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			source: "http:///example.com#video=h264#drawtext=fontsize=12",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i http:///example.com -c:v libx264 -g 50 -profile:v high -level:v 4.1 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -vf "drawtext=fontsize=12:text='%{localtime\:%Y-%m-%d %X}'" -f nut -write_index 0 -`,
		},
		{
			source: "http:///example.com#video=h264#width=640#drawtext=fontsize=12",
			expect: `ffmpeg -hide_banner -fflags nobuffer -flags low_delay -i http:///example.com -c:v libx264 -g 50 -profile:v high -level:v 4.1 -preset:v superfast -tune:v zerolatency -pix_fmt:v yuv420p -an -vf "scale=640:-1,drawtext=fontsize=12:text='%{localtime\:%Y-%m-%d %X}'" -f nut -write_index 0 -`,
		},
		{
			source: "http:///example.com#video=h264#drawtext=fontsize=12#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format nv12 -hwaccel_flags allow_profile_mismatch -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_vaapi -g 50 -bf 0 -profile:v high -level:v 4.1 -sei:v 0 -an -vf "drawtext=fontsize=12:text='%{localtime\:%Y-%m-%d %X}',format=nv12,hwupload" -f nut -write_index 0 -`,
		},
		{
			source: "http:///example.com#video=h264#width=640#drawtext=fontsize=12#hardware=vaapi",
			expect: `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format nv12 -hwaccel_flags allow_profile_mismatch -fflags nobuffer -flags low_delay -i http:///example.com -c:v h264_vaapi -g 50 -bf 0 -profile:v high -level:v 4.1 -sei:v 0 -an -vf "scale=640:-1,drawtext=fontsize=12:text='%{localtime\:%Y-%m-%d %X}',format=nv12,hwupload" -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsVersion(t *testing.T) {
	defer func(v string) { verAV = v }(verAV)
	verAV = ffmpeg.Version61
	tests := []struct {
		name   string
		source string
		expect string
	}{
		{
			source: "/media/bbb.mp4",
			expect: `ffmpeg -hide_banner -readrate_initial_burst 0.001 -re -i /media/bbb.mp4 -c copy -f nut -write_index 0 -`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := parseArgs(test.source)
			if got, want := args.String(), test.expect; got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestParseArgsOutput(t *testing.T) {
	original := defaults
	defaults = maps.Clone(defaults)
	t.Cleanup(func() { defaults = original })

	defaults["output/test"] = "-f mpegts -"
	defaults["test"] = "-f flv -"
	defaults["legacy"] = "-f mpegts -"

	for _, tc := range []struct {
		name   string
		params string
		want   string
	}{
		{"default", "", "-f nut -write_index 0 -"},
		{"empty", "#output=", "-f nut -write_index 0 -"},
		{"NUT", "#output=nut", "-f nut -write_index 0 -"},
		{"RTSP", "#output=rtsp", "-user_agent ffmpeg/go2rtc -rtsp_transport tcp -f rtsp {output}"},
		{"MJPEG", "#video=mjpeg#output=mjpeg", "-f mjpeg -"},
		{"RAW", "#video=raw/yuv420p#output=raw", "-f yuv4mpegpipe -"},
		{"AAC", "#audio=aac#output=aac", "-f adts -"},
		{"WAV", "#audio=pcma#output=wav", "-f wav -"},
		{"custom template", "#output=test", "-f mpegts -"},
		{"legacy template", "#output=legacy", "-f mpegts -"},
		{"raw arguments", "#output=-f mpegts -", "-f mpegts -"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := parseArgs("/media/bbb.mp4" + tc.params)
			if got, want := args.Output, tc.want; got != want {
				t.Fatalf("output = %q, want %q", got, want)
			}
			if !strings.HasSuffix(args.String(), " "+tc.want) {
				t.Fatalf("args = %q, want output suffix %q", args.String(), tc.want)
			}
		})
	}

	defaults["output"] = "-f mpegts -"
	if got, want := parseArgs("/media/bbb.mp4").Output, "-f mpegts -"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if got, want := parseArgs("/media/bbb.mp4#video=mjpeg#output=mjpeg").Output, "-f mjpeg -"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestParseArgsNUT(t *testing.T) {
	mockFFmpegVersion(t)
	mockRTSPLocation(t)

	const name = "test-nut-pipe-camera"
	stream, err := streams.New(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	original := defaults
	defaults = maps.Clone(defaults)
	t.Cleanup(func() { defaults = original })
	defaults["input/custom"] = "-i {input}"
	defaults["output/custom"] = "-f rtsp {output}"

	for _, tt := range []struct {
		params string
		pipe   bool
	}{
		{"", true},
		{"#audio=opus", true},
		{"#video=h264", true},
		{"#video=h264#hardware=cuda", true},
		{"#async", true},
		{"#audio=auto", true},
		{"#input=nut", true},
		{"#input=rtsp", false},
		{"#input=rtsp/udp", false},
		{"#input=custom", false},
		{"#input=-i {input}", false},
		{"#input=rtsp#query=video", false},
		{"#output=rtsp", true},
		{"#output=custom", true},
		{"#output=mjpeg", true},
		{"#input=nut#output=nut", true},
		{"#input=rtsp#output=nut", false},
		{"#input=rtsp#output=rtsp", false},
		{"#input=nut#output=rtsp", true},
	} {
		t.Run(tt.params, func(t *testing.T) {
			source := name + tt.params
			args := parseArgs(source)
			if got := strings.Contains(args.Input, "-f nut -i pipe:0"); got != tt.pipe {
				t.Fatalf("input = %q, want NUT pipe = %v", args.Input, tt.pipe)
			}
			if !tt.pipe && !strings.Contains(args.Input, "rtsp://") {
				t.Fatalf("RTSP input not found: %s", args.Input)
			}
			if got := args.stream == stream; got != tt.pipe {
				t.Fatalf("local pipe = %v, want %v", got, tt.pipe)
			}
		})
	}

	for _, params := range []string{"#query=video", "#input=nut#query=video"} {
		if prod, err := newProducer("ffmpeg:" + name + params); prod != nil || err == nil {
			t.Fatalf("%s: producer = %v, error = %v", params, prod, err)
		}
	}

	defaults["output"] = "-f rtsp {output}"
	if args := parseArgs(name); args.stream != stream || args.Output != defaults["output"] {
		t.Fatal("configured RTSP output must not change NUT input")
	}
	if args := parseArgs(name + "#output=nut"); args.Output != defaults["output/nut"] {
		t.Fatal("explicit NUT output must override configured RTSP output")
	}

	defaults["input"] = "-f nut -probesize 32 -i {input}"
	defaults["nut"] = defaults["input"]
	for _, params := range []string{"", "#input=nut"} {
		if args := parseArgs(name + params); args.Input != "-f nut -probesize 32 -i pipe:0" {
			t.Fatalf("NUT input template: %s", args.Input)
		}
	}
}

func TestProducerAutoInput(t *testing.T) {
	mockFFmpegVersion(t)
	mockRTSPLocation(t)

	const name = "test-nut-auto-camera"
	stream, err := streams.New(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	for _, input := range []string{"", "nut", "rtsp"} {
		source := "ffmpeg:" + name + "#audio=auto"
		if input != "" {
			source += "#input=" + input
		}

		prod, err := newProducer(source)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := prod.(*Producer)
		if !ok {
			t.Fatalf("producer = %T, want auto producer", prod)
		}

		media := p.Medias[0]
		if _, err = p.GetTrack(media, media.Codecs[0]); err != nil {
			t.Fatal(err)
		}

		if got, want := parseArgs(p.newURL()[7:]).stream == stream, input != "rtsp"; got != want {
			t.Fatalf("%s: NUT input = %v, want %v", p.newURL(), got, want)
		}
	}
}

func TestLoopSources(t *testing.T) {
	streams.HandleFunc("ffmpeg", newProducer)

	for _, tt := range []struct {
		name    string
		sources []string
	}{
		{"loop-base", nil},
		{"loop-middle", []string{"ffmpeg:loop-base#audio=pcma"}},
		{"loop-end", []string{"ffmpeg:loop-middle#audio=pcmu"}},
		{"loop-a", []string{"ffmpeg:loop-b"}},
		{"loop-b", []string{
			"ffmpeg:loop-c",
			"ffmpeg:loop-middle",
			"ffmpeg:loop-b",
			"ffmpeg:loop-alias",
			"ffmpeg:rtsp://camera/stream",
		}},
		{"loop-c", []string{"ffmpeg:loop-a"}},
	} {
		if _, err := streams.New(tt.name, tt.sources...); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { streams.Delete(tt.name) })
	}
	if _, err := streams.Patch("loop-alias", "loop-b"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("loop-alias") })

	if got := loopSources(streams.Get("loop-end")); len(got) != 0 {
		t.Fatalf("acyclic chain excluded: %v", got)
	}
	want := []string{"ffmpeg:loop-c", "ffmpeg:loop-b", "ffmpeg:loop-alias"}
	if got := loopSources(streams.Get("loop-b")); !slices.Equal(got, want) {
		t.Fatalf("loop sources = %v, want %v", got, want)
	}
}

func TestParseArgsRTSPUnavailable(t *testing.T) {
	mockFFmpegVersion(t)

	const name = "test-rtsp-unavailable"
	if _, err := streams.New(name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	// Without a local RTSP server, pipe and remote URL inputs still work.
	if parseArgs(name) == nil || parseArgs("rtsp://example.com/stream") == nil {
		t.Fatal("unexpected input error")
	}

	source := name + "#input=rtsp"
	if _, err := newProducer("ffmpeg:" + source); err == nil {
		t.Fatal("expected an error without a local RTSP server")
	}

	streams.RedirectFunc("rtsp", func(string) (string, error) {
		return "", errors.New("test redirect error")
	})
	t.Cleanup(resetRTSPLocation)

	if _, err := newProducer("ffmpeg:" + source); err == nil {
		t.Fatal("expected a redirect error")
	}
}

func mockRTSPLocation(t *testing.T) {
	t.Helper()

	streams.RedirectFunc("rtsp", func(source string) (string, error) {
		if strings.HasPrefix(source, "rtsp://") {
			return "", nil
		}
		return "rtsp://127.0.0.1:18554/" + url.PathEscape(source[5:]), nil
	})
	t.Cleanup(resetRTSPLocation)
}

func resetRTSPLocation() {
	streams.RedirectFunc("rtsp", func(string) (string, error) { return "", nil })
}

// These tests exercise source selection without requiring an FFmpeg binary.
func mockFFmpegVersion(t *testing.T) {
	t.Helper()

	oldFF, oldErr := verFF, verErr
	verFF, verErr = "test", nil
	t.Cleanup(func() { verFF, verErr = oldFF, oldErr })
}
