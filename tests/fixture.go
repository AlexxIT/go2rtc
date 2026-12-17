package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type fixturePID struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}

// Return the stat fields starting at state (field 3). The process name in
// parentheses can contain spaces and closing parentheses.
func procStat(pid string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join("/proc", pid, "stat"))
	if err != nil {
		return nil, err
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		return nil, errors.New("malformed proc stat")
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 {
		return nil, errors.New("short proc stat")
	}
	return f, nil
}

func readPID(pid int) (fixturePID, string, error) {
	f, err := procStat(strconv.Itoa(pid))
	if err != nil {
		return fixturePID{}, "", err
	}
	start, err := strconv.ParseUint(f[19], 10, 64)
	return fixturePID{pid, start}, f[0], err
}
func readMarker(path string) (p fixturePID, err error) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	return
}
func pidState(p fixturePID) string {
	q, state, e := readPID(p.PID)
	if os.IsNotExist(e) || (e == nil && p.Start != q.Start) {
		return "gone"
	}
	if e != nil {
		return "unknown"
	}
	return state
}
func writeMarker(path string, b []byte) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if e := os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
func recordPID(path string) error {
	p, _, e := readPID(os.Getpid())
	if e != nil {
		return e
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	return writeMarker(path, b)
}
func fixtureLaunches(dir string) ([]fixturePID, error) {
	paths, e := filepath.Glob(filepath.Join(dir, "launch-*.json"))
	if e != nil {
		return nil, e
	}
	out := make([]fixturePID, 0, len(paths))
	for _, path := range paths {
		p, e := readMarker(path)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, nil
}
func fixtureBlock() []byte {
	b := make([]byte, 320)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// fixtureHeader is an independent little-endian PCM WAV writer used as an oracle.
func fixtureHeader(length uint32) []byte {
	return fixtureAudioHeader(length, 1, 16000)
}

// Generate mono PCM, A-law or mu-law WAV without using go2rtc code.
func fixtureAudioHeader(length uint32, tag uint16, rate uint32) []byte {
	fmtSize, bits := 16, uint16(16)
	if tag != 1 {
		fmtSize, bits = 18, 8
	}
	b := make([]byte, 28+fmtSize)
	copy(b, "RIFF")
	n := length
	if n != 0xffffffff {
		n += uint32(len(b) - 8)
	}
	binary.LittleEndian.PutUint32(b[4:], n)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], uint32(fmtSize))
	binary.LittleEndian.PutUint16(b[20:], tag)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint32(b[28:], rate*uint32(bits/8))
	binary.LittleEndian.PutUint16(b[32:], bits/8)
	binary.LittleEndian.PutUint16(b[34:], bits)
	copy(b[20+fmtSize:], "data")
	binary.LittleEndian.PutUint32(b[24+fmtSize:], length)
	return b
}
func holdFixture() {
	for {
		time.Sleep(time.Hour)
	}
}
func writeStdout(b []byte) error { _, e := os.Stdout.Write(b); return e }
func recordSignals(dir, name string) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for sig := range ch {
			if e := writeMarker(filepath.Join(dir, name), []byte(strconv.Itoa(int(sig.(syscall.Signal))))); e != nil {
				fmt.Fprintln(os.Stderr, e)
				os.Exit(1)
			}
		}
	}()
}

// runFixture handles the runner's private subprocess modes.
func runFixture(mode, dir string, args []string) error {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if mode == "descendant" {
		recordSignals(dir, "child-signal")
		if e := recordPID(filepath.Join(dir, "child.json")); e != nil {
			return e
		}
		holdFixture()
		return nil
	}
	prev, e := fixtureLaunches(dir)
	if e != nil {
		return e
	}
	for _, p := range prev {
		if pidState(p) != "gone" {
			if e = writeMarker(filepath.Join(dir, "overlap.json"), []byte(fmt.Sprint(p))); e != nil {
				return e
			}
		}
	}
	if e = recordPID(filepath.Join(dir, fmt.Sprintf("launch-%d.json", os.Getpid()))); e != nil {
		return e
	}
	if e = recordPID(filepath.Join(dir, "pid.json")); e != nil {
		return e
	}
	switch mode {
	case "garbage":
		if e = writeStdout(make([]byte, 4096)); e != nil {
			return e
		}
		holdFixture()
	case "early-exit":
		fmt.Fprint(os.Stderr, strings.Repeat("X", 7000)+"\nEXEC-SUITE-EXIT-7\n")
		os.Exit(7)
	case "slow-probe":
		for _, v := range fixtureHeader(0xffffffff) {
			if e = writeStdout([]byte{v}); e != nil {
				return e
			}
			time.Sleep(60 * time.Millisecond)
		}
		holdFixture()
	case "paced", "pipe-stall":
		if e = writeStdout(fixtureHeader(0xffffffff)); e != nil {
			return e
		}
		for {
			if e = writeStdout(fixtureBlock()); e != nil {
				return e
			}
			if mode == "pipe-stall" {
				holdFixture()
			}
			time.Sleep(100 * time.Millisecond)
		}
	case "reconnect":
		if e = writeStdout(fixtureHeader(0xffffffff)); e != nil {
			return e
		}
		// The first child ends after twenty packets; its replacement keeps streaming.
		for i := 0; len(prev) > 0 || i < 20; i++ {
			if e = writeStdout(fixtureBlock()); e != nil {
				return e
			}
			time.Sleep(25 * time.Millisecond)
		}
	case "sink", "sink-drain":
		n, e := strconv.Atoi(args[0])
		if e != nil || n < 0 || n > 32<<20 {
			return errors.New("invalid sink size")
		}
		b := make([]byte, n)
		if _, e = io.ReadFull(os.Stdin, b); e != nil {
			return e
		}
		if e = writeMarker(filepath.Join(dir, "received.bin"), b); e != nil {
			return e
		}
		if mode == "sink-drain" {
			_, e = io.Copy(io.Discard, os.Stdin)
			return e
		}
		return nil
	case "sink-stall", "sink-close":
		if mode == "sink-close" {
			_ = os.Stdin.Close()
		}
		if e = writeMarker(filepath.Join(dir, "ready"), []byte("1")); e != nil {
			return e
		}
		holdFixture()
	case "group":
		recordSignals(dir, "parent-signal")
		argv := helperArgs("descendant", dir)
		cmd := exec.Command(argv[0], argv[1:]...)
		if e = cmd.Start(); e != nil {
			return e
		}
		defer cmd.Process.Release()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, e = os.Stat(filepath.Join(dir, "child.json")); e == nil {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("child not ready")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if e = writeStdout(fixtureHeader(0xffffffff)); e != nil {
			return e
		}
		holdFixture()
	case "rtsp-silent":
		return silentRTSP(dir, args[0])
	default:
		return fmt.Errorf("unknown helper mode %q", mode)
	}
	return nil
}

type rtspClient struct {
	Conn    net.Conn
	r       *bufio.Reader
	seq     int
	session string
}

func dialRTSP(target string) (*rtspClient, error) {
	u, e := url.Parse(target)
	if e != nil {
		return nil, e
	}
	c, e := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if e != nil {
		return nil, e
	}
	return &rtspClient{Conn: c, r: bufio.NewReader(c)}, nil
}
func (r *rtspClient) Request(method, target string, headers map[string]string, body []byte) ([]byte, error) {
	if e := r.Conn.SetDeadline(time.Now().Add(8 * time.Second)); e != nil {
		return nil, e
	}
	r.seq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s RTSP/1.0\r\nCSeq: %d\r\n", method, target, r.seq)
	if r.session != "" {
		fmt.Fprintf(&b, "Session: %s\r\n", r.session)
	}
	for k, v := range headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	if len(body) > 0 {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	}
	b.WriteString("\r\n")
	if _, e := io.WriteString(r.Conn, b.String()); e != nil {
		return nil, e
	}
	if len(body) > 0 {
		if _, e := r.Conn.Write(body); e != nil {
			return nil, e
		}
	}
	tp := textproto.NewReader(r.r)
	status, e := tp.ReadLine()
	if e != nil {
		return nil, e
	}
	h, e := tp.ReadMIMEHeader()
	if e != nil {
		return nil, e
	}
	if v := h.Get("Session"); v != "" {
		r.session = strings.SplitN(v, ";", 2)[0]
	}
	n := 0
	if v := h.Get("Content-Length"); v != "" {
		n, e = strconv.Atoi(v)
		if e != nil || n < 0 || n > 1<<20 {
			return nil, errors.New("invalid RTSP content length")
		}
	}
	data := make([]byte, n)
	if _, e = io.ReadFull(r.r, data); e != nil {
		return nil, e
	}
	if !strings.HasPrefix(status, "RTSP/1.0 200") {
		return nil, fmt.Errorf("%s: %s %s", method, status, data)
	}
	return data, nil
}
func silentRTSP(dir, target string) error {
	if e := writeMarker(filepath.Join(dir, fmt.Sprintf("rtsp-target-%d.txt", os.Getpid())), []byte(target)); e != nil {
		return e
	}
	c, e := dialRTSP(target)
	if e != nil {
		return e
	}
	defer c.Conn.Close()
	sdp := []byte("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Test\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n")
	if _, e = c.Request("ANNOUNCE", target, map[string]string{"Content-Type": "application/sdp"}, sdp); e != nil {
		return e
	}
	if _, e = c.Request("SETUP", target+"/trackID=0", map[string]string{"Transport": "RTP/AVP/TCP;unicast;interleaved=0-1"}, nil); e != nil {
		return e
	}
	if _, e = c.Request("RECORD", target, nil, nil); e != nil {
		return e
	}
	if e = writeMarker(filepath.Join(dir, fmt.Sprintf("rtsp-ready-%d", os.Getpid())), []byte("1")); e != nil {
		return e
	}
	holdFixture()
	return nil
}

// ReadRTP reads the next RTP packet from an interleaved TCP session.
// The test uses a single audio track, channel zero and the basic RTP header.
func (r *rtspClient) ReadRTP(timeout time.Duration) ([]byte, error) {
	if e := r.Conn.SetReadDeadline(time.Now().Add(timeout)); e != nil {
		return nil, e
	}
	for {
		var h [4]byte
		if _, e := io.ReadFull(r.r, h[:]); e != nil {
			return nil, e
		}
		if h[0] != '$' {
			return nil, fmt.Errorf("invalid interleaved header: %q", h)
		}
		b := make([]byte, binary.BigEndian.Uint16(h[2:]))
		if _, e := io.ReadFull(r.r, b); e != nil {
			return nil, e
		}
		if h[1] != 0 {
			continue
		}
		if len(b) < 12 || b[0] != 0x80 {
			return nil, errors.New("unexpected RTP header")
		}
		return b[12:], nil
	}
}
