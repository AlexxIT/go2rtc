package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func outputScenarios(root, binary string) []testCase {
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	const base = "ffmpeg:fixture.mp4#video=copy#audio=copy"
	var cases []testCase
	for _, tc := range []struct {
		name, source, query string
		spec                mediaSpec
	}{
		{"OutputDefault", base, "", av},
		{"OutputVideo", base, "?video", mediaSpec{video: "h264", width: 160, height: 120}},
		{"OutputAudio", base, "?audio", mediaSpec{audio: "aac", rate: 48000}},
		{"OutputFilters", base, "?format=nut&audio=aac&video=h264&unknown", av},
		{"OutputMP4", base, "?format=mp4", av},
		{"OutputMP4Video", base, "?format=mp4&video=h264", mediaSpec{video: "h264", width: 160, height: 120}},
		{"OutputMP4Audio", base, "?format=mp4&audio=aac", mediaSpec{audio: "aac", rate: 48000}},
		{"OutputWAV", "ffmpeg:fixture.mp4#audio=pcma", "?format=wav", mediaSpec{audio: "pcm_alaw", rate: 8000}},
		{"OutputWAVPCM", "ffmpeg:fixture.mp4#audio=pcma", "?format=wav&audio=s16le/16000", mediaSpec{audio: "pcm_s16le", rate: 16000}},
		{"OutputHEVC", "ffmpeg:fixture.mp4#video=h265", "?video=h265", mediaSpec{video: "hevc", width: 160, height: 120}},
		{"OutputMJPEG", "ffmpeg:fixture.mp4#video=mjpeg#width=80#height=60", "?video=mjpeg", mediaSpec{video: "mjpeg", width: 80, height: 60}},
		{"OutputMJPEGFormat", "ffmpeg:fixture.mp4#video=mjpeg#width=80#height=60", "?format=mjpeg", mediaSpec{video: "mjpeg", width: 80, height: 60}},
		{"OutputMJPEGRaw", "ffmpeg:fixture.mp4#video=raw/yuv420p#width=80#height=60", "?format=mjpeg", mediaSpec{video: "mjpeg", width: 80, height: 60}},
		{"OutputRAW", "ffmpeg:fixture.mp4#video=raw/yuv420p#width=80#height=60", "?video=raw", mediaSpec{video: "rawvideo", width: 80, height: 60}},
		{"OutputOpus", "ffmpeg:fixture.mp4#audio=opus", "?audio=opus", mediaSpec{audio: "opus", rate: 48000}},
		{"OutputPCMA", "ffmpeg:fixture.mp4#audio=pcma", "?audio=pcma", mediaSpec{audio: "pcm_alaw", rate: 8000}},
		{"OutputPCMU", "ffmpeg:fixture.mp4#audio=pcmu", "?audio=pcmu", mediaSpec{audio: "pcm_mulaw", rate: 8000}},
		{"OutputPCM", "ffmpeg:fixture.mp4#audio=pcm/16000", "?audio", mediaSpec{audio: "pcm_s16be", rate: 16000}},
		{"OutputPCML", "ffmpeg:fixture.mp4#audio=pcml/16000", "?audio", mediaSpec{audio: "pcm_s16le", rate: 16000}},
		{"OutputG722", "ffmpeg:fixture.mp4#audio=g722", "?audio=g722", mediaSpec{audio: "adpcm_g722", rate: 16000}},
	} {
		cases = append(cases, testCase{tc.name, func(t *scenario) {
			outputCapture(t, root, binary, tc.source, tc.query, tc.spec)
		}})
	}
	cases = append(cases,
		testCase{"OutputInvalidQuery", func(t *scenario) { outputInvalidQuery(t, root, binary) }},
		testCase{"OutputSpeakerHeader", func(t *scenario) { outputSpeakerHeader(t, root, binary, false) }},
		testCase{"OutputExplicitAPI", func(t *scenario) { outputSpeakerHeader(t, root, binary, true) }},
	)
	for _, tc := range []struct {
		name, query string
		spec        mediaSpec
	}{
		{"ExecOutputAV", "?video&audio", av},
		{"ExecOutputSpeaker", "?speaker", mediaSpec{}},
		{"ExecOutputVideoSpeaker", "?video&speaker", mediaSpec{video: "h264", width: 160, height: 120}},
		{"ExecOutputAudioSpeaker", "?audio&speaker", mediaSpec{audio: "aac", rate: 48000}},
		{"ExecOutputDuplex", "?video&audio&speaker", av},
	} {
		cases = append(cases, testCase{tc.name, func(t *scenario) {
			execOutput(t, root, binary, tc.query, tc.spec)
		}})
	}
	return cases
}

// Output mode must not mix diagnostics with media. Keep the stdout pipe
// independent of the existing process helper's combined diagnostic log.
func startOutputProcess(t *scenario, dir, label, binary string, in, out *os.File, args ...string) *process {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir, cmd.WaitDelay = dir, 2*time.Second
	if in != nil {
		cmd.Stdin = in
	}
	if out != nil {
		cmd.Stdout = out
	}
	path := filepath.Join(dir, label+".log")
	log, err := os.Create(path)
	if err != nil {
		cancel()
		t.fail(err)
	}
	fmt.Fprintln(log, cmd.Args)
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		_ = log.Close()
		cancel()
		t.fail(err)
	}
	p := &process{cmd: cmd, done: make(chan struct{}), log: path, cancel: cancel}
	go func() { p.err = cmd.Wait(); _ = log.Close(); close(p.done); cancel() }()
	t.cleanup(p.stop)
	return p
}

func outputConfig(t *scenario, dir string, sources any) string {
	name := filepath.Join(dir, "output.json")
	b, err := json.MarshalIndent(map[string]any{
		"app":     map[string]any{"modules": []string{"api", "ws", "rtsp", "webrtc", "exec", "ffmpeg", "mp4", "mjpeg"}},
		"ffmpeg":  map[string]string{"file": "-stream_loop -1 -re -i {input}"},
		"streams": map[string]any{"camera": sources},
		"log":     map[string]string{"level": "debug", "exec": "trace"},
	}, "", "  ")
	must(t, err)
	must(t, os.WriteFile(name, b, 0600))
	return name
}

func outputWait(t *scenario, p *process) {
	select {
	case <-p.done:
		b, err := os.ReadFile(p.log)
		must(t, err)
		require(t, !bytes.Contains(b, []byte("WARNING: DATA RACE")), "race detector report: %s", p.log)
		if e, ok := p.err.(*exec.ExitError); ok {
			require(t, e.ExitCode() != 66, "race detector exit status: %s", p.log)
		}
	case <-time.After(waitTimeout):
		t.failf("output did not exit: %s", p.log)
	}
}

func outputCapture(t *scenario, root, binary, source, query string, spec mediaSpec) {
	// Reuse the isolated directory, fixture and /proc cleanup checks of the
	// integration server. The tested process itself has no network listeners.
	s := newServer(t, root, binary)
	config := outputConfig(t, s.dir, source)
	r, w, err := os.Pipe()
	must(t, err)
	t.cleanup(func() { _ = r.Close(); _ = w.Close() })
	p := startOutputProcess(t, s.dir, "output", binary, nil, w, "-c", config, "-o", "camera"+query)
	must(t, w.Close())
	params, err := url.ParseQuery(strings.TrimPrefix(query, "?"))
	must(t, err)
	format := params.Get("format")
	if format == "" {
		format = "nut"
	}

	// Force the independent demuxer and map every track. Mapping just the
	// expected tracks would hide a regression in output track filtering.
	args := append(append([]string{}, ffmpegArgs...), "-xerror", "-abort_on", "empty_output_stream", "-f", format, "-i", "pipe:0", "-map", "0", "-c", "copy", "-t", "3", "-f", "nut", "capture.nut")
	startOutputProcess(t, s.dir, "capture-record", "ffmpeg", r, nil, args...).success(t)
	must(t, r.Close())
	// Closing the reader may cause SIGPIPE or a reported write error; the
	// important contract is prompt exit, not a successful exit status.
	outputWait(t, p)
	validateMedia(t, s.dir, "capture", "capture.nut", spec)
}

func outputInvalidQuery(t *scenario, root, binary string) {
	s := newServer(t, root, binary)
	config := outputConfig(t, s.dir, "exec:sleep 60")
	for i, tc := range []struct{ target, want string }{
		{"missing", "stream not found"},
		{"camera?format=invalid", "unsupported format"},
		{"camera?format=mp4&speaker", "mp4: speaker is not supported"},
		{"camera?format=wav&speaker", "wav: only audio output is supported"},
		{"camera?format=wav&video", "wav: only audio output is supported"},
		{"camera?audio=%ZZ", "invalid URL escape"},
	} {
		label := "invalid-" + strconv.Itoa(i)
		f, err := os.Create(filepath.Join(s.dir, label+".nut"))
		must(t, err)
		t.cleanup(func() { _ = f.Close() })
		p := startOutputProcess(t, s.dir, label, binary, nil, f, "-c", config, "--output", tc.target)
		outputWait(t, p)
		must(t, f.Close())
		log, err := os.ReadFile(p.log)
		must(t, err)
		require(t, p.err != nil && strings.Contains(string(log), tc.want), "%s: exit=%v log=%s", tc.target, p.err, log)
		info, err := os.Stat(f.Name())
		must(t, err)
		require(t, info.Size() == 0, "invalid output wrote media: %s", tc.target)
	}
}

// A speaker-only output must advertise the reverse channel and close stdout
// BEFORE receiving any input. There is no FFmpeg-compatible media track.
func outputSpeakerHeader(t *scenario, root, binary string, enableAPI bool) {
	s := newServer(t, root, binary)
	folder := filepath.Join(s.dir, "sink")
	config := outputConfig(t, s.dir, helperSource(t, "sink-drain", folder, "backchannel=1#format=pcm", "320"))
	stdin, mic, err := os.Pipe()
	must(t, err)
	t.cleanup(func() { _ = stdin.Close(); _ = mic.Close() })
	r, w, err := os.Pipe()
	must(t, err)
	t.cleanup(func() { _ = r.Close(); _ = w.Close() })
	args := []string{"-c", config}
	var address string
	if enableAPI {
		address = fmt.Sprintf("127.0.0.1:%d", allocatePorts(t, 1))
		args = append(args, "-c", "api.listen="+address)
	}
	p := startOutputProcess(t, s.dir, "speaker", binary, stdin, w, append(args, "-o", "camera?speaker")...)
	must(t, stdin.Close())
	must(t, w.Close())
	must(t, r.SetReadDeadline(time.Now().Add(waitTimeout)))
	header, err := io.ReadAll(io.LimitReader(r, 64<<10))
	must(t, err)
	require(t, len(header) < 64<<10 && bytes.HasPrefix(header, []byte("nut/multimedia container\x00")) && bytes.Contains(header, []byte("speaker\x02\x00")), "unexpected NUT speaker header: %x", header)
	must(t, os.WriteFile(filepath.Join(s.dir, "speaker-header.nut"), header, 0600))
	p.alive(t)
	_, err = os.Stat(folder)
	require(t, os.IsNotExist(err), "speaker started without reverse audio")
	if enableAPI {
		status, _, body, err := request("GET", "http://"+address+"/api/streams", 3*time.Second)
		must(t, err)
		require(t, status == 200 && bytes.Contains(body, []byte(`"camera"`)), "explicit API listener: %d %s", status, body)
	} else {
		// No sources have been started, so any socket FD belongs to an unwanted
		// listener (or another unexpected network operation) in output mode.
		fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", p.cmd.Process.Pid))
		must(t, err)
		for _, fd := range fds {
			link, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", p.cmd.Process.Pid, fd.Name()))
			if os.IsNotExist(err) { // an unrelated FD may close during enumeration
				continue
			}
			must(t, err)
			require(t, !strings.HasPrefix(link, "socket:["), "unexpected socket in output mode: %s", link)
		}
	}
	// Feed an independently muxed NUT stream only after stdout EOF.
	payload := bytes.Repeat(fixtureBlock(), 64)
	must(t, os.WriteFile(filepath.Join(s.dir, "speaker.wav"), append(fixtureHeader(uint32(len(payload))), payload...), 0600))
	// Use a small prefix as the sink oracle: the remaining paced input allows
	// the async graph to deliver the bytes before end-of-stream cleanup.
	args = append(append([]string{}, ffmpegArgs...), "-re", "-i", "speaker.wav", "-c:a", "pcm_s16le", "-f", "nut", "pipe:1")
	startOutputProcess(t, s.dir, "speaker-input", "ffmpeg", nil, mic, args...).success(t)
	must(t, mic.Close())
	eventually(t, waitTimeout, "direct speaker received PCM", func() bool { _, err := os.Stat(filepath.Join(folder, "received.bin")); return err == nil })
	b, err := os.ReadFile(filepath.Join(folder, "received.bin"))
	must(t, err)
	require(t, bytes.Equal(b, payload[:320]), "direct speaker bytes differ: %d", len(b))
	// The destination may stop after the finite sink exits; both EOF and an
	// error are possible, but the CLI must not remain blocked.
	outputWait(t, p)
	assertReaped(t, folder)
}

func execOutput(t *scenario, root, binary, query string, spec mediaSpec) {
	payload := bytes.Repeat(fixtureBlock(), 128)
	var folder string
	speaker := strings.Contains(query, "speaker")
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		folder = filepath.Join(s.dir, "sink")
		sources := []string{"ffmpeg:fixture.mp4#video=copy#audio=copy"}
		if speaker {
			sources = append(sources, helperSource(t, "sink", folder, "backchannel=1#format=pcm", strconv.Itoa(len(payload))))
		}
		config := outputConfig(t, s.dir, sources)
		argv := []string{binary, "-c", config, "-o", "camera" + query}
		for i, v := range argv {
			require(t, !strings.Contains(v, "#"), "output argument contains #")
			argv[i] = strconv.Quote(v)
		}
		streamsConfig(c)["output"] = "exec:" + strings.Join(argv, " ") + "#starttimeout=15#timeout=5"
	}})
	var capture *process
	if spec.video != "" || spec.audio != "" {
		if speaker {
			capture = s.capture(t, "capture", s.rtspInput("output"), spec, 0)
			eventually(t, waitTimeout, "output viewer connected", func() bool {
				capture.alive(t)
				v, err := s.info("output")
				if err != nil || len(v.Consumers) != 1 || len(v.Producers) != 1 || len(v.Producers[0].Medias) == 0 {
					return false
				}
				info, err := os.Stat(filepath.Join(s.dir, "capture.nut"))
				return err == nil && info.Size() > 0
			})
		} else {
			s.check(t, "capture", s.rtspInput("output"), spec, 3)
		}
	}
	if speaker {
		h := waveSource(t, payload, 20*time.Millisecond)
		play(t, s, "output", h.URL+"/tone.wav")
		path := filepath.Join(folder, "received.bin")
		eventually(t, waitTimeout, "nested speaker received PCM", func() bool { _, err := os.Stat(path); return err == nil })
		b, err := os.ReadFile(path)
		must(t, err)
		require(t, bytes.Equal(b, payload), "nested speaker bytes differ: got %d want %d", len(b), len(payload))
		play(t, s, "output", "")
		if capture != nil {
			// Prove that the same recording continues to receive media after
			// the reverse audio consumer is removed, not merely that its
			// FFmpeg process is still alive.
			target := filepath.Join(s.dir, "capture.nut")
			before, err := os.Stat(target)
			must(t, err)
			progress := filepath.Join(s.dir, "capture.progress")
			var baseline int64
			eventually(t, waitTimeout, "recording timestamp", func() bool {
				capture.alive(t)
				var ok bool
				baseline, ok = recordingTimeUS(progress)
				return ok
			})
			// Require enough additional media to satisfy the audio and video
			// validators, regardless of bitrate or startup buffering.
			eventually(t, waitTimeout, "media after speaker disconnect", func() bool {
				capture.alive(t)
				info, err := os.Stat(target)
				pts, ok := recordingTimeUS(progress)
				return err == nil && info.Size() > before.Size() && ok && pts-baseline >= 2500000
			})
			capture.finishRecording(t)
			s.validate(t, "capture", spec)
		}
		assertReaped(t, folder)
	}
}

// FFmpeg's progress report uses microseconds, independent of the stream time
// base. Ignore incomplete reports while FFmpeg is appending to the file.
func recordingTimeUS(path string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 2; i >= 0; i-- {
		if value, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "out_time_us="); ok {
			if us, err := strconv.ParseInt(value, 10, 64); err == nil && us >= 0 {
				return us, true
			}
		}
	}
	return 0, false
}
