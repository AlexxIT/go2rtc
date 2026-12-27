package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func additionalScenarios(root, binary string) []testCase {
	return append([]testCase{
		{"HomeAssistant", func(t *scenario) { homeAssistant(t, root, binary) }},
		{"Frigate", func(t *scenario) { frigate(t, root, binary) }},
		{"HomeAssistantVideoOnly", func(t *scenario) { homeAssistantVideoOnly(t, root, binary) }},
		{"HomeAssistantConcurrentPreload", func(t *scenario) { homeAssistantConcurrentPreload(t, root, binary) }},
		{"HomeAssistantConcurrentViewers", func(t *scenario) { homeAssistantConcurrentViewers(t, root, binary) }},
		{"HomeAssistantGenericCamera", func(t *scenario) { homeAssistantGenericCamera(t, root, binary) }},
		{"HomeAssistantICE", func(t *scenario) { homeAssistantICE(t, root, binary) }},
		{"FrigateMicrophoneProbe", func(t *scenario) { frigateMicrophoneProbe(t, root, binary) }},
		// TODO: Re-enable after fixing RTP discontinuities on producer reconnect.
		// https://github.com/AlexxIT/go2rtc/issues/2404
		// {"FrigateReconnect", func(t *scenario) { frigateReconnect(t, root, binary) }},
		{"FrigateTwoWayAudio", func(t *scenario) { frigateTwoWayAudio(t, root, binary) }},
		{"ConcurrentClients", func(t *scenario) { concurrentClients(t, newServer(t, root, binary)) }},
		{"MultipleSources", func(t *scenario) { multipleSources(t, root, binary) }},
		{"SelfAudioTranscode", func(t *scenario) { selfTranscode(t, root, binary, false) }},
		{"SelfVideoTranscode", func(t *scenario) { selfTranscode(t, root, binary, true) }},
		{"RTSPDefaultQuery", func(t *scenario) { rtspDefaultQuery(t, root, binary) }},
		{"RTSPMediaFilter", func(t *scenario) { rtspMediaFilter(t, root, binary) }},
		{"FFmpegMultipleAudio", func(t *scenario) { ffmpegMultipleAudio(t, root, binary) }},
		{"FFmpegRotate", func(t *scenario) { ffmpegRotate(t, root, binary) }},
		{"Preload", func(t *scenario) { preload(t, root, binary) }},
		{"APIAuth", func(t *scenario) { apiAuth(t, root, binary) }},
		{"APILocalAuthBypass", func(t *scenario) { apiLocalAuthBypass(t, root, binary) }},
		{"APIRemoteAuth", func(t *scenario) { apiRemoteAuth(t, root, binary) }},
		{"RTSPDisabled", func(t *scenario) { rtspDisabled(t, root, binary) }},
		{"APIAllowPaths", func(t *scenario) { apiAllowPaths(t, root, binary) }},
		{"APIBasePath", func(t *scenario) { apiBasePath(t, root, binary) }},
		{"APIUnsafeSources", func(t *scenario) { apiUnsafeSources(t, root, binary) }},
		{"APIDisabled", func(t *scenario) { apiDisabled(t, root, binary) }},
		{"Modules", func(t *scenario) { modules(t, root, binary) }},
		{"ConfigOverride", func(t *scenario) { configOverride(t, root, binary) }},
		{"ExecAllowPaths", func(t *scenario) { execAllowPaths(t, root, binary) }},
	}, frigateMSEScenarios(root, binary)...)
}

func streamsConfig(c map[string]any) map[string]any { return c["streams"].(map[string]any) }

func activeProducers(v streamInfo) int {
	n := 0
	for _, p := range v.Producers {
		if len(p.Medias) > 0 {
			n++
		}
	}
	return n
}

// Launch all clients before waiting for any of them to connect. Their reads
// overlap for several seconds; check that a single source serves all clients.
func concurrentClients(t *scenario, s *server) {
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	const n = 6
	clients := make([]*process, n)
	for i := range clients {
		input := s.rtspInput("base")
		if i%2 == 1 {
			input = s.httpInput("stream.mp4", "base")
		}
		clients[i] = s.capture(t, fmt.Sprintf("client-%d", i), input, av, 8)
	}
	eventually(t, waitTimeout, "all concurrent clients", func() bool {
		for _, p := range clients {
			p.alive(t)
		}
		v, e := s.info("base")
		return e == nil && len(v.Consumers) == n && activeProducers(v) == 1
	})
	require(t, len(s.children(t)) == 1, "expected one source process: %v", s.children(t))
	for _, p := range clients {
		p.success(t)
	}
	for i := range clients {
		s.validate(t, fmt.Sprintf("client-%d", i), av)
	}
}

func multipleSources(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["combined"] = []string{"ffmpeg:fixture.mp4#video=copy", "ffmpeg:fixture.mp4#audio=pcma"}
	}})
	spec := mediaSpec{"h264", "pcm_alaw", 160, 120, 8000}
	p := s.capture(t, "combined", s.rtspInput("combined?video=h264&audio=pcma"), spec, 5)
	eventually(t, waitTimeout, "two active producers", func() bool { p.alive(t); v, e := s.info("combined"); return e == nil && activeProducers(v) == 2 })
	p.success(t)
	s.validate(t, "combined", spec)
}

func selfTranscode(t *scenario, root, binary string, video bool) {
	original := "ffmpeg:fixture.mp4#video=copy#audio=copy"
	transcode := "ffmpeg:self#audio=pcma"
	query := "video=h264&audio=pcma"
	spec := mediaSpec{"h264", "pcm_alaw", 160, 120, 8000}
	if video {
		transcode = "ffmpeg:self#video=h265#width=128#height=96"
		query = "video=h265&audio=aac"
		spec = mediaSpec{"hevc", "aac", 128, 96, 48000}
	}
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["self"] = []string{original, transcode}
		// Keep the encoder modest on CI and supply frequent keyframes.
		if video {
			c["ffmpeg"].(map[string]string)["h265"] = "-c:v libx265 -preset ultrafast -tune zerolatency -g 10 -x265-params pools=1:frame-threads=1 -pix_fmt yuv420p"
		}
	}})
	// The native client is kept connected when the transcoding client arrives.
	native := s.capture(t, "native", s.rtspInput("self?video=h264&audio=aac"), mediaSpec{"h264", "aac", 160, 120, 48000}, 0)
	eventually(t, waitTimeout, "native client", func() bool {
		native.alive(t)
		v, e := s.info("self")
		return e == nil && len(v.Consumers) == 1 && activeProducers(v) == 1
	})
	p := s.capture(t, "converted", s.rtspInput("self?"+query), spec, 5)
	eventually(t, waitTimeout, "self-referencing transcoder", func() bool {
		p.alive(t)
		native.alive(t)
		v, e := s.info("self")
		return e == nil && activeProducers(v) == 2 && len(v.Consumers) >= 3
	})
	require(t, len(s.children(t)) == 2, "expected original and transcoder processes: %v", s.children(t))
	p.success(t)
	eventually(t, 5*time.Second, "transcoder stopped while native client is still active", func() bool { native.alive(t); return len(s.children(t)) == 1 })
	native.finishRecording(t)
	s.validate(t, "converted", spec)
	s.validate(t, "native", mediaSpec{"h264", "aac", 160, 120, 48000})
}

func exactTracks(t *scenario, s *server, label, name string, want map[string]int) {
	// Inspect SDP/stream metadata directly rather than mapping only first tracks.
	b := run(t, s.dir, label, "ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-analyzeduration", "1000000", "-show_streams", "-of", "json", s.rtsp+"/"+name)
	var v struct {
		Streams []track `json:"streams"`
	}
	must(t, json.Unmarshal(b, &v))
	got := map[string]int{}
	for _, tr := range v.Streams {
		got[tr.Codec]++
	}
	require(t, len(got) == len(want), "tracks %v, want %v", got, want)
	for c, n := range want {
		require(t, got[c] == n, "tracks %v, want %v", got, want)
	}
}
func rtspDefaultQuery(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["rtsp"].(map[string]string)["default_query"] = "video=h264"
	}})
	exactTracks(t, s, "default-query", "base", map[string]int{"h264": 1})
	exactTracks(t, s, "query-override", "base?audio=aac", map[string]int{"aac": 1})
}
func rtspMediaFilter(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		streamsConfig(c)["video_only"] = s.rtsp + "/base#media=video#backchannel=0#keepalive=-1"
	}})
	exactTracks(t, s, "media-filter", "video_only?video&audio", map[string]int{"h264": 1})
}
func ffmpegMultipleAudio(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["multi_audio"] = "ffmpeg:fixture.mp4#video=copy#audio=copy#audio=pcmu"
	}})
	exactTracks(t, s, "multiple-audio", "multi_audio?video&audio=all", map[string]int{"h264": 1, "aac": 1, "pcm_mulaw": 1})
}
func ffmpegRotate(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["rotate"] = "ffmpeg:fixture.mp4#video=h264#rotate=90"
		c["ffmpeg"].(map[string]string)["bin"] = "ffmpeg"
	}})
	// Allow a full 50-frame GOP at 10 fps plus 2.5 seconds of video.
	s.check(t, "rotated", s.rtspInput("rotate"), mediaSpec{video: "h264", width: 120, height: 160}, 7.5)
}
func preload(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{beforeConfig: []string{"-c", "preload.yaml"}, configure: func(s *server, c map[string]any) {
		// The public config patcher edits block YAML, so keep a real writable file.
		must(t, os.WriteFile(filepath.Join(s.dir, "preload.yaml"), []byte("preload:\n  base: video=h264\n"), 0600))
	}})
	eventually(t, waitTimeout, "preloaded source", func() bool {
		v, e := s.info("base")
		return e == nil && activeProducers(v) == 1 && len(v.Consumers) == 1
	})
	// Delete preload explicitly so the ordinary cleanup can verify no child remains.
	status, _, b, e := request("DELETE", s.api("preload", "src", "base"), 5*time.Second)
	must(t, e)
	require(t, status == 200, "delete preload: %d %s", status, b)
}
func execAllowPaths(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["exec"] = map[string]any{"allow_paths": []string{"ffmpeg"}}
		streamsConfig(c)["blocked"] = "exec:sleep 60"
	}})
	status, _, b, e := request("GET", s.api("streams", "src", "blocked", "video", "h264"), 5*time.Second)
	must(t, e)
	require(t, status == 500 && strings.Contains(string(b), "allow_paths"), "blocked exec: %d %s", status, b)
	// The permitted executable still works.
	s.check(t, "allowed", s.rtspInput("exec_ts"), mediaSpec{"h264", "aac", 160, 120, 48000}, 2.5)
}
