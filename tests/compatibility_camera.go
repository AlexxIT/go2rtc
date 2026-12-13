package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A small independent RTSP camera. FFmpeg supplies real encoded RTP packets;
// the fixture controls RTSP sessions, packet clocks and the microphone track.
type compatibilityCamera struct {
	ln       net.Listener
	stop     chan struct{}
	mu       sync.Mutex
	wg       sync.WaitGroup
	sessions []*cameraSession
	sdp      string
	packets  []cameraPacket
	period   [2]uint32
	span     time.Duration
	stall    chan struct{}
	stalled  chan struct{}
	mic      chan []byte
}

type cameraPacket struct {
	track int
	at    time.Duration
	data  []byte
}

type cameraSession struct {
	conn                net.Conn
	id                  int
	name                string
	video, talk, closed bool
	frames              int
}

func newCompatibilityCamera(t *scenario, root string) *compatibilityCamera {
	dir, err := os.MkdirTemp(root, "rtsp-camera-")
	must(t, err)
	sdpBody, tracks := captureCameraRTP(t, root, dir)
	cam := &compatibilityCamera{stop: make(chan struct{}), stall: make(chan struct{}), stalled: make(chan struct{}, 1), mic: make(chan []byte, 256)}
	for i, packets := range tracks {
		require(t, len(packets) > 30, "camera RTP track %d: only %d packets", i, len(packets))
		clock := [2]uint32{90000, 48000}[i]
		step := [2]uint32{9000, 1024}[i]
		first := binary.BigEndian.Uint32(packets[0][4:8])
		var last uint32
		for j, data := range packets {
			require(t, data[1]&127 == byte(96+i), "unexpected camera RTP payload type")
			if j > 0 {
				require(t, binary.BigEndian.Uint16(data[2:4]) == binary.BigEndian.Uint16(packets[j-1][2:4])+1, "camera RTP sequence discontinuity on track %d, packet %d", i, j)
			}
			last = binary.BigEndian.Uint32(data[4:8]) - first
			binary.BigEndian.PutUint32(data[4:8], last)
			cam.packets = append(cam.packets, cameraPacket{i, time.Duration(last) * time.Second / time.Duration(clock), data})
		}
		if i == 1 {
			// MPEG4-GENERIC may aggregate several 1024-sample AAC access
			// units in one RTP packet. Account for all of the final units.
			data := packets[len(packets)-1]
			require(t, len(data) >= 14 && data[0] == 0x80, "unexpected AAC RTP header")
			bits := binary.BigEndian.Uint16(data[12:14])
			require(t, bits >= 16 && bits%16 == 0, "invalid AAC AU header length: %d", bits)
			step *= uint32(bits / 16)
		}
		cam.period[i] = last + step
		cam.span = max(cam.span, time.Duration(cam.period[i])*time.Second/time.Duration(clock))
	}
	slices.SortStableFunc(cam.packets, func(a, b cameraPacket) int { return cmp.Compare(a.at, b.at) })
	var sdp strings.Builder
	track := -1
	for _, line := range strings.Split(strings.ReplaceAll(sdpBody, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "m=") {
			if track >= 0 {
				fmt.Fprintf(&sdp, "a=control:trackID=%d\r\n", track)
			}
			track++
		}
		if line != "" && !strings.HasPrefix(line, "a=control:") && !strings.HasPrefix(line, "a=sendonly") && !strings.HasPrefix(line, "a=recvonly") {
			sdp.WriteString(line + "\r\n")
		}
	}
	require(t, track == 1, "unexpected FFmpeg SDP: %s", sdpBody)
	fmt.Fprintf(&sdp, "a=control:trackID=%d\r\n", track)
	cam.sdp = sdp.String()
	cam.ln, err = net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.cleanup(cam.close)
	cam.wg.Add(1)
	go cam.accept()
	return cam
}

// Capture FFmpeg's SDP and RTP in one RTSP/TCP publishing session. No UDP
// packet loss or version-dependent SDP file generation is involved.
func captureCameraRTP(t *scenario, root, dir string) (string, [2][][]byte) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer ln.Close()
	args := append(append([]string{}, ffmpegArgs...), "-i", filepath.Join(root, "fixture.mp4"),
		"-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-t", "6", "-f", "rtsp", "-rtsp_transport", "tcp", "rtsp://"+ln.Addr().String()+"/capture")
	p := start(t, dir, "packetize", "ffmpeg", 15*time.Second, args...)
	must(t, ln.SetDeadline(time.Now().Add(5*time.Second)))
	conn, err := ln.AcceptTCP()
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
	sdp, tracks, err := readCameraRTP(conn)
	must(t, err)
	p.success(t)
	must(t, os.WriteFile(filepath.Join(dir, "camera.sdp"), []byte(sdp), 0644))
	return sdp, tracks
}

func readCameraRTP(conn net.Conn) (sdp string, tracks [2][][]byte, err error) {
	r := bufio.NewReader(conn)
	tp := textproto.NewReader(r)
	channels := map[byte]int{}
	recording := false
	for {
		b, e := r.Peek(1)
		if e != nil {
			return sdp, tracks, e
		}
		if b[0] == '$' {
			var h [4]byte
			if _, e = io.ReadFull(r, h[:]); e != nil {
				return sdp, tracks, e
			}
			data := make([]byte, binary.BigEndian.Uint16(h[2:]))
			if _, e = io.ReadFull(r, data); e != nil {
				return sdp, tracks, e
			}
			if track, ok := channels[h[1]]; ok {
				if !recording || len(data) < 12 || data[0]>>6 != 2 {
					return sdp, tracks, fmt.Errorf("invalid RTP on capture channel %d", h[1])
				}
				tracks[track] = append(tracks[track], data)
			} // Ignore the RTCP channels.
			continue
		}
		line, e := tp.ReadLine()
		if e != nil {
			return sdp, tracks, e
		}
		parts := strings.Fields(line)
		if len(parts) != 3 || parts[2] != "RTSP/1.0" {
			return sdp, tracks, fmt.Errorf("invalid capture request: %s", line)
		}
		h, e := tp.ReadMIMEHeader()
		if e != nil {
			return sdp, tracks, e
		}
		var body []byte
		if value := h.Get("Content-Length"); value != "" {
			n, e := strconv.Atoi(value)
			if e != nil || n < 0 || n > 1<<20 {
				return sdp, tracks, fmt.Errorf("invalid capture Content-Length: %s", value)
			}
			body = make([]byte, n)
			if _, e = io.ReadFull(r, body); e != nil {
				return sdp, tracks, e
			}
		}
		response := "RTSP/1.0 200 OK\r\nCSeq: " + h.Get("CSeq") + "\r\n"
		switch parts[0] {
		case "OPTIONS":
			response += "Public: OPTIONS, ANNOUNCE, SETUP, RECORD, TEARDOWN\r\n"
		case "ANNOUNCE":
			sdp = string(body)
		case "SETUP":
			// FFmpeg's RTSP muxer names its tracks streamid=0 and streamid=1.
			_, id, ok := strings.Cut(parts[1], "streamid=")
			track, e := strconv.Atoi(id)
			transport := h.Get("Transport")
			_, pair, ok2 := strings.Cut(transport, "interleaved=")
			first, _, _ := strings.Cut(pair, "-")
			ch, e2 := strconv.Atoi(first)
			if !ok || !ok2 || e != nil || e2 != nil || track < 0 || track >= len(tracks) || ch < 0 || ch > 254 {
				return sdp, tracks, fmt.Errorf("invalid capture SETUP: %s, %s", line, transport)
			}
			channels[byte(ch)] = track
			response += "Session: 1\r\nTransport: " + transport + "\r\n"
		case "RECORD":
			if sdp == "" || len(channels) != len(tracks) {
				return sdp, tracks, fmt.Errorf("capture RECORD without SDP and two tracks")
			}
			recording = true
			response += "Session: 1\r\n"
		case "TEARDOWN":
			response += "Session: 1\r\n"
		default:
			return sdp, tracks, fmt.Errorf("unexpected capture request: %s", line)
		}
		if parts[0] == "TEARDOWN" {
			// FFmpeg sends TEARDOWN asynchronously and may close immediately.
			_, _ = io.WriteString(conn, response+"\r\n")
			return sdp, tracks, nil
		}
		if _, e = io.WriteString(conn, response+"\r\n"); e != nil {
			return sdp, tracks, e
		}
	}
}

func (c *compatibilityCamera) url(name string) string {
	return "rtsp://" + c.ln.Addr().String() + "/" + name
}

func (c *compatibilityCamera) close() {
	close(c.stop)
	_ = c.ln.Close()
	c.mu.Lock()
	for _, s := range c.sessions {
		_ = s.conn.Close()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *compatibilityCamera) accept() {
	defer c.wg.Done()
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		c.mu.Lock()
		select {
		case <-c.stop:
			c.mu.Unlock()
			conn.Close()
			return
		default:
		}
		s := &cameraSession{conn: conn, id: len(c.sessions) + 1}
		c.sessions = append(c.sessions, s)
		c.wg.Add(1)
		c.mu.Unlock()
		go c.serve(s)
	}
}

// Counts only played sessions, not metadata-only DESCRIBE connections.
func (c *compatibilityCamera) state(name string) (played, video, talk, frames int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.sessions {
		if s.name != name {
			continue
		}
		if s.video {
			played++
			frames += s.frames
			if !s.closed {
				video++
			}
		}
		if s.talk && !s.closed {
			talk++
		}
	}
	return
}

func (c *compatibilityCamera) dropVideo(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.sessions {
		if s.name == name && s.video && !s.closed {
			_ = s.conn.Close()
			return true
		}
	}
	return false
}

func (c *compatibilityCamera) serve(s *cameraSession) {
	defer c.wg.Done()
	done := make(chan struct{})
	var writers sync.WaitGroup
	defer func() {
		close(done)
		s.conn.Close()
		writers.Wait()
		c.mu.Lock()
		s.closed = true
		c.mu.Unlock()
	}()
	r := bufio.NewReader(s.conn)
	var writeMu sync.Mutex
	write := func(b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_, err := s.conn.Write(b)
		return err
	}
	channels := [3]int{-1, -1, -1}
	playing := false
	for {
		p, err := r.Peek(1)
		if err != nil {
			return
		}
		if p[0] == '$' {
			var h [4]byte
			if _, err = io.ReadFull(r, h[:]); err != nil {
				return
			}
			data := make([]byte, binary.BigEndian.Uint16(h[2:]))
			if _, err = io.ReadFull(r, data); err != nil {
				return
			}
			if int(h[1]) == channels[2] && len(data) >= 12 && data[0] == 0x80 && data[1]&127 == 8 {
				select {
				case c.mic <- bytes.Clone(data[12:]):
				default:
				}
			}
			continue
		}
		tp := textproto.NewReader(r)
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		parts := strings.Fields(line)
		if len(parts) != 3 {
			return
		}
		h, err := tp.ReadMIMEHeader()
		if err != nil {
			return
		}
		if n, _ := strconv.Atoi(h.Get("Content-Length")); n > 0 {
			if n > 1<<20 {
				return
			}
			if _, err = io.CopyN(io.Discard, r, int64(n)); err != nil {
				return
			}
		}
		u, err := url.Parse(parts[1])
		if err != nil {
			return
		}
		response := "RTSP/1.0 200 OK\r\nCSeq: " + h.Get("CSeq") + "\r\n"
		var body string
		switch parts[0] {
		case "OPTIONS":
			response += "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN, GET_PARAMETER\r\n"
		case "DESCRIBE":
			name := strings.Trim(u.Path, "/")
			c.mu.Lock()
			s.name = name
			c.mu.Unlock()
			if name == "slow" {
				select {
				case c.stalled <- struct{}{}:
				default:
				}
				select {
				case <-c.stall:
				case <-c.stop:
					return
				}
			}
			body = c.sdp
			if h.Get("Require") == "www.onvif.org/ver20/backchannel" {
				body += "m=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=control:trackID=2\r\na=sendonly\r\n"
			}
			response += fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n", len(body))
		case "SETUP":
			_, id, ok := strings.Cut(u.Path, "trackID=")
			i, e := strconv.Atoi(id)
			transport := h.Get("Transport")
			_, ch, ok2 := strings.Cut(transport, "interleaved=")
			first, _, _ := strings.Cut(ch, "-")
			channel, e2 := strconv.Atoi(first)
			if !ok || !ok2 || e != nil || e2 != nil || i < 0 || i >= len(channels) || channel < 0 || channel > 254 {
				return
			}
			channels[i] = channel
			response += fmt.Sprintf("Session: %d;timeout=60\r\nTransport: %s\r\n", s.id, transport)
		case "PLAY", "GET_PARAMETER", "TEARDOWN":
			response += fmt.Sprintf("Session: %d\r\n", s.id)
		default:
			return
		}
		if write([]byte(response+"\r\n"+body)) != nil {
			return
		}
		if parts[0] == "TEARDOWN" {
			return
		}
		if parts[0] == "PLAY" && !playing {
			playing = true
			c.mu.Lock()
			s.video = channels[0] >= 0
			s.talk = channels[2] >= 0
			c.mu.Unlock()
			if channels[0] >= 0 || channels[1] >= 0 {
				writers.Add(1)
				go func(channels [3]int) { defer writers.Done(); defer s.conn.Close(); c.replay(s, channels, done, write) }(channels)
			}
		}
	}
}

func (c *compatibilityCamera) replay(s *cameraSession, channels [3]int, done <-chan struct{}, write func([]byte) error) {
	start := time.Now()
	// Restart clocks, sequence numbers and SSRCs on every new RTSP session.
	// The downstream consumer, not the fixture, must handle this discontinuity.
	base := uint32(0x50000000)
	if s.id%2 == 0 {
		base = 0x10000000
	}
	seq := [2]uint16{uint16(s.id * 7919), uint16(s.id * 1229)}
	for loop := uint32(0); ; loop++ {
		for _, p := range c.packets {
			ch := channels[p.track]
			if ch < 0 {
				continue
			}
			timer := time.NewTimer(time.Until(start.Add(time.Duration(loop)*c.span + p.at)))
			select {
			case <-done:
				timer.Stop()
				return
			case <-c.stop:
				timer.Stop()
				return
			case <-timer.C:
			}
			b := make([]byte, 4+len(p.data))
			b[0] = '$'
			b[1] = byte(ch)
			binary.BigEndian.PutUint16(b[2:4], uint16(len(p.data)))
			copy(b[4:], p.data)
			seq[p.track]++
			binary.BigEndian.PutUint16(b[6:8], seq[p.track])
			binary.BigEndian.PutUint32(b[8:12], base+loop*c.period[p.track]+binary.BigEndian.Uint32(p.data[4:8]))
			binary.BigEndian.PutUint32(b[12:16], uint32(s.id*100+p.track+1))
			if write(b) != nil {
				return
			}
			if p.track == 0 && p.data[1]&128 != 0 {
				c.mu.Lock()
				s.frames++
				c.mu.Unlock()
			}
		}
	}
}
