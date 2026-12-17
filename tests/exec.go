package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func execScenarios(root, binary string) []testCase {
	return []testCase{
		{"ExecPipeReconnect", func(t *scenario) { execPipeReconnect(t, root, binary) }},
		{"ExecPipeReadDeadlineRefresh", func(t *scenario) { execPipeReadDeadlineRefresh(t, root, binary) }},
		{"ExecPipeTimeoutDisabled", func(t *scenario) { execPipeTimeoutDisabled(t, root, binary) }},
		{"ExecRTSPReconnect", func(t *scenario) { execRTSPReconnect(t, root, binary, false) }},
		{"ExecRTSPTimeoutDisabled", func(t *scenario) { execRTSPReconnect(t, root, binary, true) }},
		{"ExecBackchannelWAV", func(t *scenario) { execBackchannelBytes(t, root, binary, true, 1, 16000, "") }},
		{"ExecBackchannelPCM", func(t *scenario) { execBackchannelBytes(t, root, binary, false, 1, 16000, "") }},
		{"ExecBackchannelWAVPCMA", func(t *scenario) { execBackchannelBytes(t, root, binary, true, 6, 8000, "") }},
		{"ExecBackchannelWAVPCMU", func(t *scenario) { execBackchannelBytes(t, root, binary, true, 7, 8000, "") }},
		{"ExecBackchannelWAV22050", func(t *scenario) { execBackchannelBytes(t, root, binary, true, 1, 22050, "s16le/22050") }},
		{"ExecBackchannelWAVAutoRate", func(t *scenario) { execBackchannelBytes(t, root, binary, true, 1, 22050, "s16le") }},
		{"ExecBackchannelPCMPCMA", func(t *scenario) { execBackchannelBytes(t, root, binary, false, 6, 8000, "alaw/8000") }},
		{"ExecBackchannelPCMPCMU", func(t *scenario) { execBackchannelBytes(t, root, binary, false, 7, 8000, "mulaw/8000") }},
		{"ExecBackchannelStop", func(t *scenario) { execBackchannelStop(t, root, binary) }},
		{"ExecSourceValidation", func(t *scenario) { execSourceValidation(t, root, binary) }},
		{"ExecBackchannelFFmpegWAV", func(t *scenario) { execBackchannelFFmpegWAV(t, root, binary) }},
		{"ExecProcessGroup", func(t *scenario) { execProcessGroup(t, root, binary) }},
		{"ExecBackchannelWriteTimeout", func(t *scenario) { execBackchannelFailure(t, root, binary, false) }},
		{"ExecBackchannelBrokenPipe", func(t *scenario) { execBackchannelFailure(t, root, binary, true) }},
		{"ExecSlowProbe", func(t *scenario) {
			execProbe(t, root, binary, "slow-probe", "starttimeout=500ms#timeout=50ms", "exec: timeout")
		}},
		{"ExecInvalidHeader", func(t *scenario) { execProbe(t, root, binary, "garbage", "starttimeout=5", "unsupported header") }},
		{"ExecEarlyExitDiagnostics", func(t *scenario) { execProbe(t, root, binary, "early-exit", "starttimeout=-1", "EXEC-SUITE-EXIT-7") }},
		{"ExecMJPEGSnapshot", func(t *scenario) { execMJPEG(t, root, binary) }},
	}
}

func helperSource(t *scenario, mode, dir, query string, args ...string) string {
	exe, e := os.Executable()
	must(t, e)
	argv := append([]string{exe, "-helper", mode, dir}, args...)
	for i, v := range argv {
		require(t, !strings.Contains(v, "#"), "exec fixture path contains #")
		argv[i] = strconv.Quote(v)
	}
	return "exec:" + strings.Join(argv, " ") + "#" + query
}
func execServer(t *scenario, root, binary, mode, query string, args ...string) (*server, string) {
	var folder string
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		folder = filepath.Join(s.dir, "helper")
		streamsConfig(c)["test"] = helperSource(t, mode, folder, query, args...)
	}})
	return s, folder
}
func launches(t *scenario, folder string) []fixturePID {
	p, e := fixtureLaunches(folder)
	must(t, e)
	return p
}
func assertReaped(t *scenario, folder string) {
	require(t, len(launches(t, folder)) > 0, "missing PID marker")
	eventually(t, waitTimeout, "all recorded leaders reaped", func() bool {
		for _, p := range launches(t, folder) {
			if pidState(p) != "gone" {
				return false
			}
		}
		return true
	})
	count := len(launches(t, folder))
	time.Sleep(500 * time.Millisecond)
	require(t, count == len(launches(t, folder)), "process relaunched after consumer disconnected")
	_, e := os.Stat(filepath.Join(folder, "overlap.json"))
	require(t, os.IsNotExist(e), "old process remained during reconnect")
}
func execPipeReconnect(t *scenario, root, binary string) {
	s, folder := execServer(t, root, binary, "reconnect", "starttimeout=3#timeout=1")
	c := rtspPlay(t, s.rtsp+"/test?audio=all", "L16/16000")
	want := fixtureBlock()
	for i := 0; i < len(want); i += 2 {
		want[i], want[i+1] = want[i+1], want[i]
	}
	// The first launch emits only twenty packets. Receiving thirty on the
	// same RTSP session proves that media continued after reconnect.
	for i := 0; i < 30; i++ {
		b, e := c.ReadRTP(5 * time.Second)
		must(t, e)
		require(t, bytes.Equal(b, want), "RTP packet %d payload mismatch: %d bytes", i, len(b))
	}
	require(t, len(launches(t, folder)) >= 2, "no pipe reconnect")
	c.Conn.Close()
	assertReaped(t, folder)
}
func rtspPlay(t *scenario, target, kind string) *rtspClient {
	c, e := dialRTSP(target)
	must(t, e)
	t.cleanup(func() { c.Conn.Close() })
	sdp, e := c.Request("DESCRIBE", target, map[string]string{"Accept": "application/sdp"}, nil)
	must(t, e)
	require(t, strings.Contains(string(sdp), kind), "unexpected SDP: %s", sdp)
	base := strings.SplitN(target, "?", 2)[0]
	_, e = c.Request("SETUP", base+"/trackID=0", map[string]string{"Transport": "RTP/AVP/TCP;unicast;interleaved=0-1"}, nil)
	must(t, e)
	_, e = c.Request("PLAY", target, nil, nil)
	must(t, e)
	return c
}
func execRTSPReconnect(t *scenario, root, binary string, disabled bool) {
	timeout := "350ms"
	if disabled {
		timeout = "-1"
	}
	s, folder := execServer(t, root, binary, "rtsp-silent", "starttimeout=5#timeout="+timeout, "{output}")
	c := rtspPlay(t, s.rtsp+"/test?video=h264", "H264/90000")
	count := func() int { p, e := filepath.Glob(filepath.Join(folder, "rtsp-ready-*")); must(t, e); return len(p) }
	eventually(t, waitTimeout, "first RTSP publisher", func() bool { return count() >= 1 })
	if disabled {
		time.Sleep(1200 * time.Millisecond)
		p := launches(t, folder)
		require(t, len(p) == 1 && pidState(p[0]) != "gone", "disabled timeout caused reconnect")
	} else {
		eventually(t, 8*time.Second, "RTSP reconnect", func() bool { return count() >= 2 })
		paths, e := filepath.Glob(filepath.Join(folder, "rtsp-target-*.txt"))
		must(t, e)
		seen := map[string]bool{}
		for _, p := range paths {
			b, e := os.ReadFile(p)
			must(t, e)
			require(t, !seen[string(b)], "RTSP output URL reused: %s", b)
			seen[string(b)] = true
		}
	}
	c.Conn.Close()
	assertReaped(t, folder)
}
func waveSource(t *scenario, payload []byte, delay time.Duration) *httptest.Server {
	return waveSourceFormat(t, payload, delay, 1, 16000)
}
func waveSourceFormat(t *scenario, payload []byte, delay time.Duration, tag uint16, rate uint32) *httptest.Server {
	data := append(fixtureAudioHeader(uint32(len(payload)), tag, rate), payload...)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		for i := 0; i < len(data); i += 2560 {
			if _, e := w.Write(data[i:min(i+2560, len(data))]); e != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if delay > 0 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(delay):
				}
			}
		}
	}))
	t.cleanup(h.Close)
	return h
}
func play(t *scenario, s *server, dst, src string) {
	status, _, b, e := request("POST", s.api("streams", "dst", dst, "src", src), 15*time.Second)
	must(t, e)
	require(t, status == 200, "play HTTP %d: %s", status, b)
}
func execBackchannelBytes(t *scenario, root, binary string, wav bool, tag uint16, rate uint32, audio string) {
	payload := bytes.Repeat(fixtureBlock(), 64)
	want := payload
	query := "backchannel=1#timeout=2"
	if wav {
		query += "#format=wav"
		want = append(fixtureAudioHeader(0xffffffff, tag, rate), payload...)
	} else {
		query += "#format=pcm"
		if audio == "" {
			audio = "s16le/16000/1"
		}
	}
	if audio != "" {
		query += "#audio=" + audio
	}
	s, folder := execServer(t, root, binary, "sink", query, strconv.Itoa(len(want)))
	h := waveSourceFormat(t, payload, 10*time.Millisecond, tag, rate)
	play(t, s, "test", h.URL+"/tone.wav")
	path := filepath.Join(folder, "received.bin")
	eventually(t, 8*time.Second, "sink output", func() bool { _, e := os.Stat(path); return e == nil })
	b, e := os.ReadFile(path)
	must(t, e)
	require(t, bytes.Equal(b, want), "backchannel mismatch: got %d bytes want %d", len(b), len(want))
	assertReaped(t, folder)
}
func execBackchannelFFmpegWAV(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["speaker_wav"] = "exec:ffmpeg -hide_banner -loglevel error -f wav -probesize 32 -analyzeduration 1 -i pipe:0 -t 0.2 -c:a pcm_s16le -f s16le -y decoded.pcm#backchannel=1#format=wav#timeout=2"
	}})
	payload := bytes.Repeat(fixtureBlock(), 512)
	h := waveSource(t, payload, 10*time.Millisecond)
	play(t, s, "speaker_wav", h.URL+"/tone.wav")
	eventually(t, waitTimeout, "FFmpeg WAV sink exit", func() bool {
		b, e := os.ReadFile(filepath.Join(s.dir, "decoded.pcm"))
		return e == nil && len(b) == 6400 && len(s.children(t)) == 0
	})
	b, e := os.ReadFile(filepath.Join(s.dir, "decoded.pcm"))
	must(t, e)
	require(t, bytes.Equal(b, payload[:6400]), "decoded PCM differs")
}
func execBackchannelFailure(t *scenario, root, binary string, broken bool) {
	mode, timeout := "sink-stall", "300ms"
	if broken {
		mode, timeout = "sink-close", "-1"
	}
	s, folder := execServer(t, root, binary, mode, "backchannel=1#format=pcm#timeout="+timeout)
	h := waveSource(t, bytes.Repeat(fixtureBlock(), 32768), 5*time.Millisecond)
	play(t, s, "test", h.URL+"/long.wav")
	eventually(t, 5*time.Second, "sink started", func() bool { _, e := os.Stat(filepath.Join(folder, "ready")); return e == nil })
	eventually(t, 4*time.Second, "sink stopped before the paced source can finish", func() bool {
		for _, p := range launches(t, folder) {
			if pidState(p) != "gone" {
				return false
			}
		}
		return len(launches(t, folder)) > 0
	})
	assertReaped(t, folder)
}
func execProcessGroup(t *scenario, root, binary string) {
	s, folder := execServer(t, root, binary, "group", "starttimeout=5#timeout=-1#killsignal=15#killtimeout=350ms")
	c := rtspPlay(t, s.rtsp+"/test?audio=all", "L16/16000")
	child, e := readMarker(filepath.Join(folder, "child.json"))
	must(t, e)
	leader, e := readMarker(filepath.Join(folder, "pid.json"))
	must(t, e)
	started := time.Now()
	c.Conn.Close()
	time.Sleep(100 * time.Millisecond)
	require(t, pidState(leader) != "gone", "leader killed before grace period")
	eventually(t, 5*time.Second, "leader reaped after grace", func() bool { return pidState(leader) == "gone" })
	require(t, time.Since(started) >= 350*time.Millisecond, "killtimeout ignored")
	assertReaped(t, folder)
	eventually(t, 5*time.Second, "descendant stopped", func() bool { v := pidState(child); return v == "gone" || v == "Z" })
	for _, name := range []string{"parent-signal", "child-signal"} {
		b, e := os.ReadFile(filepath.Join(folder, name))
		must(t, e)
		require(t, string(b) == "15", "%s: %q", name, b)
	}
}
func execProbe(t *scenario, root, binary, mode, query, want string) {
	s, folder := execServer(t, root, binary, mode, query)
	ts := time.Now()
	status, _, b, e := request("GET", s.api("streams", "src", "test", "audio", "all"), 10*time.Second)
	must(t, e)
	require(t, status == 500 && strings.Contains(string(b), want), "probe %s: %d %s", mode, status, b)
	if mode == "slow-probe" {
		require(t, time.Since(ts) >= 500*time.Millisecond && time.Since(ts) < 5*time.Second, "startup deadline: %s", time.Since(ts))
	}
	if mode == "early-exit" {
		require(t, !strings.Contains(string(b), strings.Repeat("X", 4096)), "stderr tail was not bounded")
	}
	assertReaped(t, folder)
}
func execMJPEG(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		streamsConfig(c)["base"] = "exec:ffmpeg -hide_banner -loglevel error -re -f lavfi -i testsrc2=size=160x120:rate=10 -an -c:v mjpeg -threads 1 -f mjpeg -#starttimeout=8#timeout=2"
	}})
	s.snapshot(t)
}

// A streaming timeout bounds each blocking read, not the lifetime of a stream.
func execPipeReadDeadlineRefresh(t *scenario, root, binary string) {
	s, folder := execServer(t, root, binary, "paced", "starttimeout=3#timeout=1s")
	c := rtspPlay(t, s.rtsp+"/test?audio=all", "L16/16000")
	want := fixtureBlock()
	for i := 0; i < len(want); i += 2 {
		want[i], want[i+1] = want[i+1], want[i]
	}
	started := time.Now()
	for i := 0; i < 25; i++ {
		b, e := c.ReadRTP(3 * time.Second)
		must(t, e)
		require(t, bytes.Equal(b, want), "packet %d: unexpected payload", i)
	}
	require(t, time.Since(started) > time.Second, "test did not span a full timeout interval")
	require(t, len(launches(t, folder)) == 1, "paced stream restarted")
	c.Conn.Close()
	assertReaped(t, folder)
}

func execPipeTimeoutDisabled(t *scenario, root, binary string) {
	s, folder := execServer(t, root, binary, "pipe-stall", "starttimeout=3#timeout=-1")
	c := rtspPlay(t, s.rtsp+"/test?audio=all", "L16/16000")
	// Exceed the default five-second streaming timeout, not just starttimeout.
	time.Sleep(6 * time.Second)
	p := launches(t, folder)
	require(t, len(p) == 1 && fixtureRunning(p[0]), "disabled pipe timeout stopped process")
	c.Conn.Close()
	assertReaped(t, folder)
}

func execBackchannelStop(t *scenario, root, binary string) {
	s, folder := execServer(t, root, binary, "sink-stall", "backchannel=1#format=pcm#timeout=-1#starttimeout=1ms")
	h := waveSource(t, bytes.Repeat(fixtureBlock(), 32768), 5*time.Millisecond)
	play(t, s, "test", h.URL+"/long.wav")
	eventually(t, 5*time.Second, "sink started", func() bool { _, e := os.Stat(filepath.Join(folder, "ready")); return e == nil })
	// The producer is still supplying audio, but the sink never reads stdin.
	// A disabled write timeout must not terminate it automatically.
	time.Sleep(6 * time.Second)
	p := launches(t, folder)
	require(t, len(p) == 1 && fixtureRunning(p[0]), "disabled write timeout stopped process")
	play(t, s, "test", "")
	assertReaped(t, folder)
}

func execSourceValidation(t *scenario, root, binary string) {
	tests := []struct{ name, query, want string }{
		{"bad_format", "format=bad", "unsupported backchannel format"},
		{"bad_wav_codec", "format=wav#audio=opus/48000", "unsupported audio format"},
		{"bad_wav_rate", "format=wav#audio=s16le/-1", "unsupported audio format"},
		{"bad_pcm_codec", "format=pcm#audio=bad", "unsupported audio format"},
	}
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		streamsConfig(c)["empty_exec"] = "exec:"
		for _, tc := range tests {
			streamsConfig(c)[tc.name] = helperSource(t, "sink", filepath.Join(s.dir, tc.name), "backchannel=1#"+tc.query, "320")
		}
	}})
	status, _, b, e := request("GET", s.api("streams", "src", "empty_exec", "audio", "all"), 5*time.Second)
	must(t, e)
	require(t, status == 500 && strings.Contains(string(b), "empty command"), "empty exec: %d %s", status, b)
	for _, tc := range tests {
		status, _, b, e = request("GET", s.api("streams", "src", tc.name, "audio", "all"), 5*time.Second)
		must(t, e)
		require(t, status == 500 && strings.Contains(string(b), tc.want), "%s: %d %s", tc.name, status, b)
		_, e = os.Stat(filepath.Join(s.dir, tc.name))
		require(t, os.IsNotExist(e), "invalid source launched a process: %s", tc.name)
	}
}

func fixtureRunning(p fixturePID) bool {
	state := pidState(p)
	return state != "gone" && state != "Z" && state != "unknown"
}
