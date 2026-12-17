package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"
)

const waitTimeout = 15 * time.Second

var ffmpegArgs = []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}

func must(t *scenario, err error) {
	if err != nil {
		t.fail(err)
	}
}
func require(t *scenario, ok bool, format string, args ...any) {
	if !ok {
		t.failf(format, args...)
	}
}

func eventually(t *scenario, timeout time.Duration, description string, fn func() bool) {
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.failf("timed out waiting for %s", description)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func run(t *scenario, dir, label, bin string, args ...string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	log, err := os.Create(filepath.Join(dir, label+".log"))
	must(t, err)
	defer log.Close()
	fmt.Fprintln(log, cmd.Args)
	cmd.Stderr = log
	b, err := cmd.Output()
	if err != nil {
		detail, _ := os.ReadFile(log.Name())
		t.failf("%s: %v (context: %v)\n%s", label, err, ctx.Err(), detail)
	}
	return b
}

func ffmpeg(t *scenario, dir, label string, args ...string) []byte {
	return run(t, dir, label, "ffmpeg", append(append([]string{}, ffmpegArgs...), args...)...)
}

func makeFixture(t *scenario, dir string) {
	ffmpeg(t, dir, "fixture", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10", "-f", "lavfi", "-i", "sine=frequency=997:sample_rate=48000", "-t", "12", "-c:v", "libx264", "-threads:v", "1", "-preset", "ultrafast", "-tune", "zerolatency", "-g", "10", "-keyint_min", "10", "-sc_threshold", "0", "-bf", "0", "-pix_fmt", "yuv420p", "-c:a", "aac", "-ac", "1", "-b:a", "96k", "fixture.mp4")
}

// Process is reaped exactly once; done publishes the exit status to all readers.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	done   chan struct{}
	err    error
	log    string
	cancel context.CancelFunc
}

func start(t *scenario, dir, label, bin string, timeout time.Duration, args ...string) *process {
	return startProcess(t, dir, label, bin, timeout, false, args...)
}

func startProcess(t *scenario, dir, label, bin string, timeout time.Duration, interactive bool, args ...string) *process {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	path := filepath.Join(dir, label+".log")
	log, err := os.Create(path)
	if err != nil {
		cancel()
		t.fail(err)
	}
	fmt.Fprintln(log, cmd.Args)
	cmd.Stdout = log
	cmd.Stderr = log
	var stdin io.WriteCloser
	if interactive {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			log.Close()
			cancel()
			t.fail(err)
		}
	}
	if err = cmd.Start(); err != nil {
		if stdin != nil {
			stdin.Close()
		}
		log.Close()
		cancel()
		t.fail(err)
	}
	p := &process{cmd: cmd, stdin: stdin, done: make(chan struct{}), log: path, cancel: cancel}
	go func() { p.err = cmd.Wait(); _ = log.Close(); close(p.done); cancel() }()
	t.cleanup(p.stop)
	return p
}
func (p *process) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}
func (p *process) stop() {
	defer p.cancel()
	if !p.running() {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(5 * time.Second):
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
	}
}
func (p *process) alive(t *scenario) {
	if !p.running() {
		b, _ := os.ReadFile(p.log)
		t.failf("process exited: %v\n%s", p.err, b)
	}
}
func (p *process) success(t *scenario) {
	select {
	case <-p.done:
		if p.err != nil {
			b, _ := os.ReadFile(p.log)
			t.failf("process failed: %v\n%s", p.err, b)
		}
	case <-time.After(50 * time.Second):
		t.failf("process did not exit: %s", p.log)
	}
}

func ports(t *scenario) []string {
	first := allocatePorts(t, 3)
	return []string{
		net.JoinHostPort("127.0.0.1", strconv.Itoa(first)),
		net.JoinHostPort("127.0.0.1", strconv.Itoa(first+1)),
		net.JoinHostPort("127.0.0.1", strconv.Itoa(first+2)),
	}
}

type server struct {
	dir, http, rtsp, rtmp string
	proc                  *process
}
type streamInfo struct {
	Producers []struct {
		Medias []string `json:"medias"`
	} `json:"producers"`
	Consumers []json.RawMessage `json:"consumers"`
}

// All HTTP test traffic must go directly to the local test server.
var localHTTPClient = &http.Client{Transport: &http.Transport{}}

func request(method, address string, timeout time.Duration) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	res, err := localHTTPClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return res.StatusCode, res.Header, b, err
}
func (s *server) api(endpoint string, pairs ...string) string {
	q := url.Values{}
	for i := 0; i < len(pairs); i += 2 {
		q.Add(pairs[i], pairs[i+1])
	}
	return s.http + "/api/" + endpoint + "?" + q.Encode()
}
func (s *server) info(name string) (v streamInfo, err error) {
	status, _, b, err := request("GET", s.api("streams", "src", name), 3*time.Second)
	if err != nil {
		return v, err
	}
	if status != 200 {
		return v, fmt.Errorf("HTTP %d: %s", status, b)
	}
	err = json.Unmarshal(b, &v)
	return
}
func (s *server) rtspInput(name string) []string {
	return []string{"-rtsp_transport", "tcp", "-i", s.rtsp + "/" + name}
}
func (s *server) httpInput(endpoint, name string, pairs ...string) []string {
	return []string{"-i", s.api(endpoint, append([]string{"src", name}, pairs...)...)}
}

type serverOptions struct {
	configure    func(*server, map[string]any)
	ready        func(*server) bool
	args         []string
	beforeConfig []string
	yamlConfig   bool
}

func newServer(t *scenario, root, binary string) *server {
	return newConfiguredServer(t, root, binary, serverOptions{})
}

func newConfiguredServer(t *scenario, root, binary string, opt serverOptions) *server {
	dir := filepath.Join(root, t.name)
	must(t, os.Mkdir(dir, 0755))
	must(t, os.Link(filepath.Join(root, "fixture.mp4"), filepath.Join(dir, "fixture.mp4")))
	addr := ports(t)
	s := &server{dir: dir, http: "http://" + addr[0], rtsp: "rtsp://" + addr[1], rtmp: "rtmp://" + addr[2]}
	loop := "ffmpeg -hide_banner -nostdin -loglevel error -stream_loop -1 -re -i fixture.mp4"
	bad := "exec:ffmpeg -hide_banner -loglevel error -i missing-ci-input.mp4 -f mpegts -"
	streams := map[string]any{
		"base": "ffmpeg:fixture.mp4#video=copy#audio=copy", "rtsp_relay": s.rtsp + "/base#backchannel=0", "http_relay": s.api("stream.ts", "src", "base"),
		"exec_ts": "exec:" + loop + " -c copy -f mpegts -", "exec_rtsp": "exec:" + loop + " -c copy -rtsp_transport tcp -f rtsp {output}#starttimeout=10#killsignal=15#killtimeout=2",
		"resized": "ffmpeg:base#video=h264#width=80#height=60#audio=copy", "mjpeg": "ffmpeg:fixture.mp4#video=mjpeg#width=80#height=60", "raw": "ffmpeg:fixture.mp4#video=raw/yuv420p#width=80#height=60", "aac": "ffmpeg:fixture.mp4#audio=aac/16000", "pcma": "ffmpeg:fixture.mp4#audio=pcma",
		"speaker":   "exec:ffmpeg -hide_banner -nostdin -loglevel error -y -f alaw -ar 8000 -ac 1 -i - -t 2 -c:a pcm_s16le backchannel.wav#backchannel=1#format=pcm#audio=alaw/8000",
		"rtsp_push": nil, "rtmp_push": nil, "http_push": nil, "bad_exec": bad,
		"slow_exec": "exec:sleep 60#starttimeout=1", "slow_rtsp": `exec:sh -c "sleep 60" {output}#starttimeout=1`,
		"bad_rtsp": "exec:ffmpeg -hide_banner -loglevel error -i missing-ci-input.mp4 -f rtsp {output}#starttimeout=10", "fallback": []string{bad, "exec:" + loop + " -c copy -f mpegts -"},
	}
	config := map[string]any{"app": map[string]any{"modules": []string{"api", "ws", "http", "rtsp", "rtmp", "exec", "ffmpeg", "mjpeg", "mp4", "hls", "mpeg"}}, "api": map[string]string{"listen": addr[0]}, "rtsp": map[string]string{"listen": addr[1]}, "rtmp": map[string]string{"listen": addr[2]}, "log": map[string]string{"level": "debug", "ffmpeg": "error"}, "ffmpeg": map[string]string{"file": "-stream_loop -1 -re -i {input}", "finite": "-t 4"}, "streams": streams}
	if opt.configure != nil {
		opt.configure(s, config)
	}
	name := "go2rtc.json"
	var b []byte
	var err error
	if opt.yamlConfig {
		name = "go2rtc.yaml"
		b, err = yaml.Marshal(config)
	} else {
		b, err = json.MarshalIndent(config, "", "  ")
	}
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, name), b, 0600))
	s.proc = start(t, dir, "go2rtc", binary, 4*time.Minute, append(append(append([]string{}, opt.beforeConfig...), "-c", name), opt.args...)...)
	// Cleanups run in reverse order, even after a failed assertion. Keep the
	// checks separate so a failure cannot prevent shutdown or hide another one.
	t.cleanup(func() {
		require(t, !s.proc.running(), "go2rtc failed to exit: %s", s.proc.log)
		b, err := os.ReadFile(s.proc.log)
		must(t, err)
		require(t, !bytes.Contains(b, []byte("WARNING: DATA RACE")), "race detector report in %s", s.proc.log)
		if e, ok := s.proc.err.(*exec.ExitError); ok {
			require(t, e.ExitCode() != 66, "race detector exit status 66: %s", s.proc.log)
		}
	})
	t.cleanup(func() {
		s.proc.stop()
		for _, pid := range s.workPIDs() {
			id, _, err := readPID(pid)
			if err != nil {
				continue
			}
			state := pidState(id)
			if state == "gone" || state == "unknown" {
				continue
			}
			cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
			if err == nil && cwd == s.dir {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
		eventually(t, 5*time.Second, "failure cleanup to remove remaining processes", func() bool { return len(s.workPIDs()) == 0 })
	})
	// Verify natural source shutdown before stopping go2rtc itself.
	t.cleanup(func() {
		if t.failed {
			return
		}
		s.proc.alive(t)
		deadline := time.Now().Add(waitTimeout)
		for {
			children, pids := s.children(t), s.workPIDs()
			if len(children) == 0 && len(pids) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.failf("source processes did not exit: children=%v, cwd pids=%v", children, pids)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	// Keep the last readiness error so a timeout identifies the failing check.
	ready := func() error {
		if opt.ready != nil {
			if !opt.ready(s) {
				return fmt.Errorf("custom readiness check failed")
			}
			return nil
		}
		status, _, body, err := request("GET", s.api("streams"), time.Second)
		if err != nil {
			return fmt.Errorf("/api/streams: %w", err)
		}
		if status != 200 {
			return fmt.Errorf("/api/streams: HTTP %d: %s", status, body)
		}
		var names map[string]json.RawMessage
		if err = json.Unmarshal(body, &names); err != nil {
			return fmt.Errorf("/api/streams: %w: %s", err, body)
		}
		want := config["streams"].(map[string]any)
		for name := range want {
			if _, ok := names[name]; !ok {
				return fmt.Errorf("/api/streams: missing stream %q: %s", name, body)
			}
		}
		if len(names) != len(want) {
			return fmt.Errorf("/api/streams: got %d streams, want %d: %s", len(names), len(want), body)
		}
		for _, a := range addr[1:] {
			c, err := net.DialTimeout("tcp", a, time.Second)
			if err != nil {
				return fmt.Errorf("listener %s: %w", a, err)
			}
			c.Close()
		}
		status, _, body, err = request("GET", s.api("stream.ts", "src", "__missing"), time.Second)
		if err != nil {
			return fmt.Errorf("/api/stream.ts: %w", err)
		}
		if status != 404 || strings.TrimSpace(string(body)) != "stream not found" {
			return fmt.Errorf("/api/stream.ts: HTTP %d: %s", status, body)
		}
		return nil
	}
	deadline := time.Now().Add(waitTimeout)
	for {
		s.proc.alive(t)
		err := ready()
		if err == nil {
			return s
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(s.proc.log)
			t.failf("timed out waiting for go2rtc listeners and streams: %v\n%s", err, b)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func (s *server) children(t *scenario) []string {
	entries, err := os.ReadDir("/proc")
	must(t, err)
	parent := strconv.Itoa(s.proc.cmd.Process.Pid)
	var children []string
	for _, e := range entries {
		pid := e.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		// Inspect PPid rather than cwd: a child may change its directory,
		// and zombies have no cwd but must still be counted.
		f, err := procStat(pid)
		if err != nil || f[1] != parent {
			continue
		}
		b, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		args := strings.ReplaceAll(strings.TrimRight(string(b), "\x00"), "\x00", " ")
		children = append(children, strings.TrimSpace(pid+" "+f[0]+" "+args))
	}
	return children
}
func (s *server) workPIDs() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		panic(fmt.Errorf("read /proc: %w", err))
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == s.proc.cmd.Process.Pid {
			continue
		}
		cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		if err == nil && cwd == s.dir {
			pids = append(pids, pid)
		}
	}
	return pids
}
