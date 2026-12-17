package main

import (
	"strings"
	"time"
)

func scenarios(root, binary string) []testCase {
	var cases []testCase
	add := func(name string, fn func(*scenario)) { cases = append(cases, testCase{name: name, run: fn}) }
	add("MediaValidators", func(t *scenario) { mediaValidators(t, root) })
	add("AACDecoderReference", func(t *scenario) { aacDecoderReference(t, root) })
	add("AACEncoderReference", func(t *scenario) { aacEncoderReference(t, root) })
	av := mediaSpec{video: "h264", audio: "aac", width: 160, height: 120, rate: 48000}
	tests := []struct {
		name  string
		input func(*server) []string
		spec  mediaSpec
	}{
		{"RTSPPull", func(s *server) []string { return s.rtspInput("base") }, av},
		{"RTSPRelay", func(s *server) []string { return s.rtspInput("rtsp_relay") }, av},
		{"ExecStdoutMPEGTS", func(s *server) []string { return s.rtspInput("exec_ts") }, av},
		{"ExecRTSPOutput", func(s *server) []string { return s.rtspInput("exec_rtsp") }, av},
		{"HTTPSource", func(s *server) []string { return s.rtspInput("http_relay") }, av},
		{"MP4", func(s *server) []string { return s.httpInput("stream.mp4", "base") }, av},
		{"MPEGTS", func(s *server) []string { return s.httpInput("stream.ts", "base") }, av},
		{"FLV", func(s *server) []string { return s.httpInput("stream.flv", "base") }, av},
		{"HLSTS", func(s *server) []string {
			return []string{"-live_start_index", "0", "-i", s.api("stream.m3u8", "src", "base")}
		}, av},
		{"HLSFMP4", func(s *server) []string {
			return []string{"-live_start_index", "0", "-i", s.api("stream.m3u8", "src", "base", "mp4", "")}
		}, av},
		{"MJPEG", func(s *server) []string { return s.httpInput("stream.mjpeg", "mjpeg") }, mediaSpec{"mjpeg", "", 80, 60, 0}},
		{"RawY4M", func(s *server) []string { return s.httpInput("stream.y4m", "raw") }, mediaSpec{"rawvideo", "", 80, 60, 0}},
		{"AACPipe", func(s *server) []string { return s.httpInput("stream.aac", "aac") }, mediaSpec{audio: "aac", rate: 16000}},
		{"WAVPipe", func(s *server) []string { return s.rtspInput("pcma") }, mediaSpec{audio: "pcm_alaw", rate: 8000}},
		{"PCMToFLAC", func(s *server) []string { return s.httpInput("stream.mp4", "pcma", "mp4", "flac") }, mediaSpec{audio: "flac", rate: 8000}},
		{"PCMToAAC", func(s *server) []string { return s.httpInput("stream.mp4", "pcma", "audio", "aac") }, mediaSpec{audio: "aac", rate: 8000}},
		{"AACToFLAC", func(s *server) []string { return s.httpInput("stream.mp4", "aac", "audio", "flac") }, mediaSpec{audio: "flac", rate: 16000}},
		{"RTMPPull", func(s *server) []string { return []string{"-i", s.rtmp + "/base/live"} }, av},
		{"ExecFallback", func(s *server) []string { return s.rtspInput("fallback") }, av},
	}
	for _, tc := range tests {
		add(tc.name, func(t *scenario) { s := newServer(t, root, binary); s.check(t, "capture", tc.input(s), tc.spec, 2.5) })
	}
	add("FFmpegTranscode", func(t *scenario) {
		s := newServer(t, root, binary)
		// The default H.264 encoder uses a 50-frame GOP (5 seconds at 10 fps).
		// Allow a full GOP plus 2.5 seconds of media if the first keyframe is missed.
		s.check(t, "capture", s.rtspInput("resized"), mediaSpec{"h264", "aac", 80, 60, 48000}, 7.5)
	})
	for _, input := range []string{"nut", "rtsp"} {
		for _, output := range []string{"nut", "rtsp"} {
			add("FFmpeg"+strings.ToUpper(input)+"To"+strings.ToUpper(output), func(t *scenario) {
				s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
					streamsConfig(c)["converted"] = "ffmpeg:base#video=copy#audio=pcmu#input=" + input + "#output=" + output
				}})
				s.check(t, "capture", s.rtspInput("converted"), mediaSpec{"h264", "pcm_mulaw", 160, 120, 8000}, 2.5)
			})
		}
	}

	add("Snapshot", func(t *scenario) { s := newServer(t, root, binary); s.snapshot(t) })
	add("ExecBackchannel", func(t *scenario) { s := newServer(t, root, binary); s.backchannel(t) })
	for _, name := range []string{"rtsp_push", "rtmp_push", "http_push"} {
		add(map[string]string{"rtsp_push": "RTSPPush", "rtmp_push": "RTMPPush", "http_push": "HTTPPush"}[name], func(t *scenario) {
			s := newServer(t, root, binary)
			var out []string
			switch name {
			case "rtsp_push":
				out = []string{"-rtsp_transport", "tcp", "-f", "rtsp", s.rtsp + "/" + name}
			case "rtmp_push":
				out = []string{"-f", "flv", s.rtmp + "/" + name + "/live"}
			case "http_push":
				out = []string{"-f", "mpegts", "-method", "POST", s.api("stream", "dst", name)}
			}
			s.publish(t, name, out, av)
		})
	}
	for _, tc := range []struct {
		name, src string
		timeout   bool
	}{{"ExecFailedStart", "bad_exec", false}, {"ExecRTSPFailedStart", "bad_rtsp", false}, {"ExecStartTimeout", "slow_exec", true}, {"ExecRTSPStartTimeout", "slow_rtsp", true}} {
		add(tc.name, func(t *scenario) {
			s := newServer(t, root, binary)
			ts := time.Now()
			status, _, body, err := request("GET", s.api("stream.mp4", "src", tc.src), 12*time.Second)
			must(t, err)
			require(t, status == 500 && len(strings.TrimSpace(string(body))) > 0, "expected HTTP 500 with error, got %d: %s", status, body)
			if tc.timeout {
				elapsed := time.Since(ts)
				require(t, strings.Contains(strings.ToLower(string(body)), "timeout") && elapsed >= 800*time.Millisecond && elapsed < 8*time.Second, "unexpected startup timeout: %s %s", elapsed, body)
				s.check(t, "after-timeout", s.rtspInput("base"), av, 2.5)
			}
		})
	}
	add("Fanout", func(t *scenario) {
		s := newServer(t, root, binary)
		first := s.capture(t, "long", s.rtspInput("base"), av, 6)
		eventually(t, waitTimeout, "first consumer", func() bool { first.alive(t); v, e := s.info("base"); return e == nil && len(v.Consumers) == 1 })
		second := s.capture(t, "short", s.httpInput("stream.mp4", "base"), av, 2.5)
		eventually(t, waitTimeout, "two consumers", func() bool {
			first.alive(t)
			second.alive(t)
			v, e := s.info("base")
			return e == nil && len(v.Consumers) == 2
		})
		children := s.children(t)
		require(t, len(children) == 1, "expected one shared source, got %v", children)
		second.success(t)
		first.success(t)
		s.validate(t, "short", av)
		s.validate(t, "long", av)
	})
	add("WebRTCICEGathering", func(t *scenario) { webRTCGather(t, root, binary, false) })
	add("WebRTCICEFilterIPs", func(t *scenario) { webRTCGather(t, root, binary, true) })
	add("WebRTCHomeAssistantTURN", func(t *scenario) { webRTCHomeAssistant(t, root, binary) })
	add("WebRTCICEOfferInherit", func(t *scenario) { webRTCWSWithICE(t, root, binary, "inherit") })
	add("WebRTCICEOfferEmpty", func(t *scenario) { webRTCWSWithICE(t, root, binary, "empty") })
	cases = append(cases, webRTCConfigScenarios(root, binary)...)
	cases = append(cases, webRTCMediaScenarios(root, binary)...)
	cases = append(cases, webRTCLiveScenarios(root, binary)...)
	cases = append(cases, outputScenarios(root, binary)...)
	return append(append(cases, additionalScenarios(root, binary)...), execScenarios(root, binary)...)
}

func (s *server) publish(t *scenario, name string, out []string, spec mediaSpec) {
	args := append(append([]string{}, ffmpegArgs...), "-stream_loop", "-1", "-re", "-i", "fixture.mp4", "-c", "copy")
	p := start(t, s.dir, "publisher", "ffmpeg", 90*time.Second, append(args, out...)...)
	defer p.stop()
	eventually(t, waitTimeout, "published tracks", func() bool {
		p.alive(t)
		v, e := s.info(name)
		if e != nil {
			return false
		}
		for _, p := range v.Producers {
			if len(p.Medias) > 0 {
				return true
			}
		}
		return false
	})
	s.check(t, "published", s.rtspInput(name), spec, 2.5)
	p.alive(t)
	p.stop()
	eventually(t, waitTimeout, "publisher disconnect", func() bool { v, e := s.info(name); return e == nil && len(v.Producers) == 0 })
}
