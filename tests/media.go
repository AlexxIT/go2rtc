package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"image/jpeg"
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

// A zero duration records until finishRecording is called. The process
// timeout still bounds the recording if a scenario fails.
func (s *server) capture(t *scenario, label string, input []string, spec mediaSpec, duration float64) *process {
	// Preserve warnings in the recording log and fail if any mapped stream
	// receives no packets, even if FFmpeg would otherwise exit successfully.
	args := append(append([]string{}, ffmpegArgs...), "-loglevel", "warning", "-abort_on", "empty_output_stream", "-probesize", "500000", "-analyzeduration", "2000000")
	if duration == 0 {
		args = append(args, "-stdin", "-progress", label+".progress")
	}
	args = append(args, input...)
	if spec.video != "" {
		args = append(args, "-map", "0:v:0")
	}
	if spec.audio != "" {
		args = append(args, "-map", "0:a:0")
	}
	args = append(args, "-c", "copy")
	if duration > 0 {
		args = append(args, "-t", strconv.FormatFloat(duration, 'f', -1, 64))
	} else {
		// Live recording checks observe file growth before the trailer is written.
		// Low-bitrate audio alone may not fill FFmpeg's AVIO buffer in time.
		args = append(args, "-flush_packets", "1")
	}
	args = append(args, "-f", "nut", label+".nut")
	return startProcess(t, s.dir, label+"-record", "ffmpeg", 45*time.Second, duration == 0, args...)
}

// Ask FFmpeg to finish normally, including writing the container trailer.
// A premature exit or a nonzero exit status is still a test failure.
func (p *process) finishRecording(t *scenario) {
	p.alive(t)
	require(t, p.stdin != nil, "recording has no stdin: %s", p.log)
	_, err := p.stdin.Write([]byte("q\n"))
	must(t, err)
	select {
	case <-p.done:
		p.success(t)
	case <-time.After(5 * time.Second):
		t.failf("recording did not finish: %s", p.log)
	}
}

func (s *server) check(t *scenario, label string, input []string, spec mediaSpec, duration float64) {
	s.capture(t, label, input, spec, duration).success(t)
	s.validate(t, label, spec)
}
func (s *server) validate(t *scenario, label string, spec mediaSpec) {
	validateMedia(t, s.dir, label, label+".nut", spec)
}

func validateMedia(t *scenario, dir, label, target string, spec mediaSpec) {
	tracks := probe(t, dir, label, target)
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
			require(t, tr.Width == spec.width && tr.Height == spec.height, "video dimensions %dx%d, want %dx%d", tr.Width, tr.Height, spec.width, spec.height)
		case "audio":
			// Opus RTP may advertise stereo even for a mono source.
			require(t, tr.Rate == strconv.Itoa(spec.rate) && (tr.Channels == 1 || tr.Codec == "opus" && tr.Channels == 2), "unexpected audio format: %+v, want %d Hz", tr, spec.rate)
		}
	}

	args := []string{"-xerror", "-threads", "1", "-i", target}
	if spec.video != "" {
		args = append(args, "-map", "0:v:0", "-an", "-vsync", "0", "-pix_fmt", "gray", "-threads:v", "1", "-f", "rawvideo", "-")
	}
	audioOutput := "-"
	if spec.audio != "" {
		if spec.video != "" {
			// Keep video on stdout and use a temporary file for the second output.
			f, err := os.CreateTemp(dir, "decoded-*.pcm")
			must(t, err)
			audioOutput = f.Name()
			defer os.Remove(audioOutput)
			must(t, f.Close())
		}
		args = append(args, "-map", "0:a:0", "-vn", "-ac", "1", "-c:a", "pcm_s16le", "-f", "s16le", audioOutput)
	}
	raw := ffmpeg(t, dir, label+"-decode", args...)
	if spec.video != "" {
		checkVideo(t, raw, spec.width, spec.height)
	}
	if spec.audio != "" {
		if audioOutput != "-" {
			var err error
			raw, err = os.ReadFile(audioOutput)
			must(t, err)
		}
		checkAudio(t, raw, spec.rate)
	}
}

func checkVideo(t *scenario, raw []byte, w, h int) {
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
func checkAudio(t *scenario, raw []byte, rate int) {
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
	img, err := jpeg.Decode(bytes.NewReader(b))
	must(t, err)
	require(t, img.Bounds().Dx() == 160 && img.Bounds().Dy() == 120, "unexpected snapshot dimensions: %v", img.Bounds())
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
	validateMedia(t, s.dir, "backchannel", target, mediaSpec{audio: "pcm_s16le", rate: 8000})
}

// Exercise the independent media validators even without a go2rtc executable.
func mediaValidators(t *scenario, dir string) {
	validateMedia(t, dir, "fixture", "fixture.mp4", mediaSpec{"h264", "aac", 160, 120, 48000})
}
