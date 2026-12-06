package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type mediaSpec struct {
	video, audio        string
	width, height, rate int
}
type track struct {
	Codec    string `json:"codec_name"`
	Kind     string `json:"codec_type"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Rate     string `json:"sample_rate"`
	Channels int    `json:"channels"`
}

func probe(t *scenario, dir, label, target string) []track {
	b := run(t, dir, label+"-probe", "ffprobe", "-hide_banner", "-v", "error", "-show_streams", "-of", "json", target)
	must(t, os.WriteFile(filepath.Join(dir, label+"-probe.json"), b, 0644))
	var info struct {
		Streams []track `json:"streams"`
	}
	must(t, json.Unmarshal(b, &info))
	return info.Streams
}
func (s *server) capture(t *scenario, label string, input []string, spec mediaSpec, duration float64) *process {
	args := append(append([]string{}, ffmpegArgs...), "-probesize", "500000", "-analyzeduration", "2000000")
	args = append(args, input...)
	if spec.video != "" {
		args = append(args, "-map", "0:v:0")
	}
	if spec.audio != "" {
		args = append(args, "-map", "0:a:0")
	}
	args = append(args, "-c", "copy", "-t", strconv.FormatFloat(duration, 'f', -1, 64), "-f", "nut", label+".nut")
	return start(t, s.dir, label+"-record", "ffmpeg", 45*time.Second, args...)
}
func (s *server) check(t *scenario, label string, input []string, spec mediaSpec, duration float64) {
	s.capture(t, label, input, spec, duration).success(t)
	s.validate(t, label, spec)
}
func (s *server) validate(t *scenario, label string, spec mediaSpec) {
	target := label + ".nut"
	tracks := probe(t, s.dir, label, target)
	want := map[string]string{}
	if spec.video != "" {
		want["video"] = spec.video
	}
	if spec.audio != "" {
		want["audio"] = spec.audio
	}
	require(t, len(tracks) == len(want), "unexpected tracks: %+v", tracks)
	for _, tr := range tracks {
		codec, ok := want[tr.Kind]
		require(t, ok && codec == tr.Codec, "unexpected track: %+v, want %v", tr, want)
		delete(want, tr.Kind)
		switch tr.Kind {
		case "video":
			checkVideo(t, s.dir, label, target, tr, spec.width, spec.height)
		case "audio":
			checkAudio(t, s.dir, label, target, tr, spec.rate)
		}
	}
}
func checkVideo(t *scenario, dir, label, target string, tr track, w, h int) {
	require(t, tr.Width == w && tr.Height == h, "video dimensions %dx%d, want %dx%d", tr.Width, tr.Height, w, h)
	raw := ffmpeg(t, dir, label+"-decode-video", "-xerror", "-threads", "1", "-i", target, "-map", "0:v:0", "-an", "-vsync", "0", "-pix_fmt", "gray", "-threads:v", "1", "-f", "rawvideo", "-")
	size := w * h
	require(t, size > 0 && len(raw)%size == 0 && len(raw)/size >= 10, "unexpected decoded video size: %d bytes", len(raw))
	hashes := map[[32]byte]bool{}
	lo, hi := byte(255), byte(0)
	for i := 0; i < len(raw); i += size {
		hashes[sha256.Sum256(raw[i:i+size])] = true
	}
	for _, v := range raw {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	require(t, len(hashes) >= 5, "video frozen or repeated: %d unique frames", len(hashes))
	require(t, int(hi)-int(lo) > 50, "video has insufficient contrast")
}
func checkAudio(t *scenario, dir, label, target string, tr track, rate int) {
	require(t, tr.Rate == strconv.Itoa(rate) && tr.Channels == 1, "audio format %+v, want %d Hz mono", tr, rate)
	raw := ffmpeg(t, dir, label+"-decode-audio", "-xerror", "-i", target, "-map", "0:a:0", "-vn", "-c:a", "pcm_s16le", "-f", "s16le", "-")
	require(t, len(raw)%2 == 0 && len(raw)/2 >= rate, "too little decoded audio: %d bytes", len(raw))
	samples := raw[rate/4*2 : len(raw)-rate/4*2]
	var sum float64
	var prev int16
	crossings := 0
	for i := 0; i < len(samples); i += 2 {
		v := int16(binary.LittleEndian.Uint16(samples[i:]))
		sum += float64(v) * float64(v)
		if i > 0 && prev <= 0 && v > 0 {
			crossings++
		}
		prev = v
	}
	n := len(samples) / 2
	rms := math.Sqrt(sum / float64(n))
	freq := float64(crossings) * float64(rate) / float64(n)
	require(t, rms > 300 && rms < 8000, "unexpected audio RMS: %.2f", rms)
	require(t, math.Abs(freq-997) <= 70, "unexpected tone frequency: %.2f Hz", freq)
}
func (s *server) snapshot(t *scenario) {
	status, headers, b, err := request("GET", s.api("frame.jpeg", "src", "base"), 25*time.Second)
	must(t, err)
	require(t, status == 200 && headers.Get("Content-Type") == "image/jpeg", "unexpected snapshot response: %d %v", status, headers)
	require(t, bytes.HasPrefix(b, []byte{0xff, 0xd8}) && bytes.HasSuffix(b, []byte{0xff, 0xd9}), "invalid JPEG markers")
	must(t, os.WriteFile(filepath.Join(s.dir, "snapshot.jpg"), b, 0644))
	tracks := probe(t, s.dir, "snapshot", "snapshot.jpg")
	require(t, len(tracks) == 1 && tracks[0].Codec == "mjpeg" && tracks[0].Width == 160 && tracks[0].Height == 120, "unexpected snapshot metadata: %+v", tracks)
	ffmpeg(t, s.dir, "snapshot-decode", "-xerror", "-i", "snapshot.jpg", "-frames:v", "1", "-f", "null", "-")
}
func (s *server) backchannel(t *scenario) {
	status, _, b, err := request("POST", s.api("streams", "dst", "speaker", "src", "ffmpeg:fixture.mp4#audio=pcma#raw=finite"), 15*time.Second)
	must(t, err)
	require(t, status == 200, "backchannel HTTP %d: %s", status, b)
	target := "backchannel.wav"
	eventually(t, waitTimeout, "backchannel output and process exit", func() bool {
		_, err := os.Stat(filepath.Join(s.dir, target))
		return err == nil && len(s.children(t)) == 0
	})
	tracks := probe(t, s.dir, "backchannel", target)
	require(t, len(tracks) == 1 && tracks[0].Codec == "pcm_s16le", "unexpected backchannel tracks: %+v", tracks)
	checkAudio(t, s.dir, "backchannel", target, tracks[0], 8000)
}

// Exercise the independent media validators even without a go2rtc executable.
func mediaValidators(t *scenario, dir string) {
	tracks := probe(t, dir, "fixture", "fixture.mp4")
	require(t, len(tracks) == 2, "unexpected fixture tracks: %+v", tracks)
	for _, tr := range tracks {
		switch tr.Kind {
		case "video":
			checkVideo(t, dir, "fixture", "fixture.mp4", tr, 160, 120)
		case "audio":
			checkAudio(t, dir, "fixture", "fixture.mp4", tr, 48000)
		default:
			t.failf("unexpected track: %+v", tr)
		}
	}
}
