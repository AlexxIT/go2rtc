package rtsp

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"net"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtcp"
)

// keyframeCamera records the methods of all sessions
type keyframeCamera struct {
	uri      string
	redirect string // answer DESCRIBE with a redirect to this URI
	server   string // Server header to include on DESCRIBE 200 OK

	mu      sync.Mutex
	methods []string
	closed  chan struct{} // one value per closed connection
}

func newKeyframeCamera(t *testing.T) *keyframeCamera {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	c := &keyframeCamera{uri: "rtsp://" + ln.Addr().String() + "/stream", closed: make(chan struct{}, 10)}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()

	return c
}

func (c *keyframeCamera) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		c.closed <- struct{}{}
	}()

	r := textproto.NewReader(bufio.NewReader(conn))
	for {
		line, err := r.ReadLine() // ex. "DESCRIBE rtsp://host/stream RTSP/1.0"
		if err != nil {
			return
		}
		header, _ := r.ReadMIMEHeader()

		method, _, _ := strings.Cut(line, " ")
		c.mu.Lock()
		c.methods = append(c.methods, method)
		c.mu.Unlock()

		res := "RTSP/1.0 200 OK\r\nCseq: " + header.Get("Cseq") + "\r\n"
		switch method {
		case MethodDescribe:
			if c.redirect != "" {
				res = "RTSP/1.0 302 Found\r\nCseq: " + header.Get("Cseq") + "\r\nLocation: " + c.redirect + "\r\n\r\n"
				break
			}
			if c.server != "" {
				res += "Server: " + c.server + "\r\n"
			}
			sdp := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\n" +
				"m=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n" +
				"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"
			res += "Content-Type: application/sdp\r\nContent-Length: " + strconv.Itoa(len(sdp)) + "\r\n\r\n" + sdp
		case MethodSetup:
			res += "Transport: RTP/AVP/TCP;unicast;interleaved=2-3\r\nSession: 1\r\n\r\n"
		case MethodTeardown:
			continue // the client closes the connection without waiting for a response
		default:
			res += "\r\n"
		}
		_, _ = conn.Write([]byte(res))
	}
}

func (c *keyframeCamera) sessions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.methods...)
}

func (c *keyframeCamera) waitClosed(t *testing.T) {
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("helper session was not closed")
	}
}

func TestRequestKeyframe(t *testing.T) {
	camera := newKeyframeCamera(t)

	conn := NewClient(camera.uri)
	conn.Keyframe = KeyframeReSETUP

	// concurrent requests start only one helper session
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn.RequestKeyframe()
		}()
	}
	wg.Wait()

	camera.waitClosed(t)
	// the helper doesn't PLAY, and ends with TEARDOWN
	if want, got := []string{MethodDescribe, MethodSetup, MethodTeardown}, camera.sessions(); !slices.Equal(got, want) {
		t.Fatalf("camera.sessions() = %v, want %v", got, want)
	}

	// RequestKeyframe is synchronous, so wg.Wait also joins the helper session.
	next := conn.keyframeNext.Load()
	if got := next; got == int64(math.MaxInt64) {
		t.Fatalf("next = %v, want different from %v", got, int64(math.MaxInt64))
	}
	conn.RequestKeyframe()
	if want, got := next, conn.keyframeNext.Load(); got != want {
		t.Fatalf("conn.keyframeNext.Load() = %v, want %v", got, want)
	}
	if got := len(camera.sessions()); got != 3 {
		t.Fatalf("len(camera.sessions()) = %v, want %v", got, 3)
	}

	// a request after the interval starts the next session
	conn.keyframeNext.Store(0)
	conn.RequestKeyframe()
	camera.waitClosed(t)
	if got := len(camera.sessions()); got != 6 {
		t.Fatalf("len(camera.sessions()) = %v, want %v", got, 6)
	}
}

// GetTrack sets the keyframe handler only for video and only with the option
func TestGetTrackKeyframe(t *testing.T) {

	for _, tc := range []struct {
		keyframe string
		kind     string
		helper   bool
	}{
		{KeyframeReSETUP, core.KindVideo, true},
		{KeyframeReSETUP, core.KindAudio, false},
		{"", core.KindVideo, false},
	} {
		camera := newKeyframeCamera(t)

		conn := NewClient(camera.uri)
		conn.Keyframe = tc.keyframe
		if err := conn.Dial(); err != nil {
			t.Fatal(err)
		}
		if err := conn.Describe(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.conn.Close() })

		var track *core.Receiver
		for _, media := range conn.Medias {
			if media.Kind == tc.kind {
				var err error
				track, err = conn.GetTrack(media, media.Codecs[0])
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := track; got == nil {
			t.Fatalf("track = %v, want non-nil", got)
		}
		main := len(camera.sessions()) // DESCRIBE, SETUP of the main session

		sender := core.NewSender(nil, track.Codec)
		sender.Bind(track)
		sender.RequestKeyframe()

		if tc.helper {
			camera.waitClosed(t)
			if want, got := []string{MethodDescribe, MethodSetup, MethodTeardown}, camera.sessions()[main:]; !slices.Equal(got, want) {
				t.Fatalf("camera.sessions()[main:] = %v, want %v", got, want)
			}
		} else {
			time.Sleep(100 * time.Millisecond)
			if got := len(camera.sessions()); got != main {
				t.Fatalf("len(camera.sessions()) = %v, want %v; %s", got, main, fmt.Sprintf("%s %s", tc.keyframe, tc.kind))
			}
		}
	}
}

func TestRequestKeyframeError(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	uri := "rtsp://" + ln.Addr().String() + "/stream"
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	} // connection refused

	conn := NewClient(uri)
	conn.Keyframe = KeyframeReSETUP

	msg := make(chan any, 1)
	conn.Listen(func(m any) { msg <- m })

	conn.RequestKeyframe()

	select {
	case m := <-msg:
		if got, ok := (m).(string); !ok || !strings.Contains(got, "RTSP keyframe") {
			t.Fatalf("m = %v, want a string containing %q", m, "RTSP keyframe")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no error")
	}
}

// A read error must release the keyframe request so it can be retried.
func TestRequestKeyframeReadError(t *testing.T) {
	t.Parallel()

	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	conn := NewClient("rtsp://" + ln.Addr().String() + "/stream")
	conn.Keyframe = KeyframeReSETUP

	var msg any
	conn.Listen(func(m any) { msg = m })

	for range 2 {
		// Simulate the end of the throttle interval without sleeping.
		conn.keyframeNext.Store(0)
		msg = nil
		done := make(chan struct{})
		go func() {
			conn.RequestKeyframe()
			close(done)
		}()

		if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		req, err := tcp.ReadRequest(bufio.NewReader(peer))
		if err != nil {
			t.Fatal(err)
		}
		if got := req.Method; got != MethodDescribe {
			t.Fatalf("req.Method = %q, want %q", got, MethodDescribe)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		} // close without sending a response

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("keyframe request did not return after read error")
		}

		if want := "RTSP keyframe: EOF"; msg != want {
			t.Fatalf("msg = %v, want %q", msg, want)
		}
		next := conn.keyframeNext.Load()
		if got := next; got <= 0 {
			t.Fatalf("next = %v, want > %v", got, 0)
		}
		if got := next; got == int64(math.MaxInt64) {
			t.Fatalf("next = %v, want different from %v", got, int64(math.MaxInt64))
		}
	}
}

// the main session followed a redirect, the helper uses the final location
func TestRequestKeyframeAfterRedirect(t *testing.T) {

	target := newKeyframeCamera(t)
	camera := newKeyframeCamera(t)
	camera.redirect = target.uri

	conn := NewClient(camera.uri)
	conn.Keyframe = KeyframeReSETUP
	if err := conn.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := conn.Describe(); err != nil {
		t.Fatal(err)
	} // redirected to target
	t.Cleanup(func() { _ = conn.conn.Close() })

	conn.RequestKeyframe()

	target.waitClosed(t)
	if want, got := []string{MethodDescribe, MethodDescribe, MethodSetup, MethodTeardown}, target.sessions(); !slices.Equal(got, want) {
		t.Fatalf("target.sessions() = %v, want %v", got, want)
	}
	if want, got := []string{MethodDescribe}, camera.sessions(); !slices.Equal(got, want) {
		t.Fatalf("camera.sessions() = %v, want %v", got, want)
	}
}

// readRTCP reads one interleaved frame and returns its channel and RTCP packet
func readRTCP(t *testing.T, r io.Reader) (byte, rtcp.Packet) {
	head := make([]byte, 4)
	_, err := io.ReadFull(r, head)
	if err != nil {
		t.Fatal(err)
	}
	if got := head[0]; got != byte('$') {
		t.Fatalf("head[0] = %v, want %v", got, byte('$'))
	}
	b := make([]byte, int(head[2])<<8|int(head[3]))
	_, err = io.ReadFull(r, b)
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := rtcp.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(pkts); got != 1 {
		t.Fatalf("len(pkts) = %v, want %v", got, 1)
	}
	return head[1], pkts[0]
}

func TestRequestKeyframeRTCP(t *testing.T) {
	for _, mode := range []string{KeyframePLI, KeyframeFIR} {
		t.Run(mode, func(t *testing.T) {
			client, camera := net.Pipe()
			defer client.Close()
			defer camera.Close()
			r := bufio.NewReader(camera)

			conn := &Conn{Keyframe: mode, conn: client}
			conn.keyframeChan.Store(2)

			// no RTP yet: the SSRC is unknown, nothing is sent
			conn.RequestKeyframe()
			_ = camera.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, err := r.ReadByte()
			if err == nil {
				t.Fatal("expected an error")
			}
			_ = camera.SetReadDeadline(time.Time{})

			conn.keyframeSSRC.Store(0x1234)
			conn.keyframeNext.Store(0)
			go conn.RequestKeyframe()
			channel, pkt := readRTCP(t, r)
			if got := channel; got != byte(3) {
				t.Fatalf("channel = %v, want %v", got, byte(3))
			} // RTCP channel of the track

			switch p := pkt.(type) {
			case *rtcp.PictureLossIndication:
				if got := mode; got != KeyframePLI {
					t.Fatalf("mode = %q, want %q", got, KeyframePLI)
				}
				if got := p.MediaSSRC; got != uint32(0x1234) {
					t.Fatalf("p.MediaSSRC = %v, want %v", got, uint32(0x1234))
				}
			case *rtcp.FullIntraRequest:
				if got := mode; got != KeyframeFIR {
					t.Fatalf("mode = %q, want %q", got, KeyframeFIR)
				}
				if got := p.MediaSSRC; got != 0 {
					t.Fatalf("p.MediaSSRC = %v, want %v", got, 0)
				} // RFC 5104: the target is only in the FCI
				if got := p.FIR[0].SSRC; got != uint32(0x1234) {
					t.Fatalf("p.FIR[0].SSRC = %v, want %v", got, uint32(0x1234))
				}
				if got := p.FIR[0].SequenceNumber; got != uint8(1) {
					t.Fatalf("p.FIR[0].SequenceNumber = %v, want %v", got, uint8(1))
				}
			default:
				t.Fatalf("unexpected packet %T", pkt)
			}

			// a request right after is throttled
			conn.RequestKeyframe()
			_ = camera.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, err = r.ReadByte()
			if err == nil {
				t.Fatal("expected an error")
			}
			_ = camera.SetReadDeadline(time.Time{})

			// the next one after the interval gets a new FIR sequence number
			conn.keyframeNext.Store(0)
			go conn.RequestKeyframe()
			_, pkt = readRTCP(t, r)
			if fir, ok := pkt.(*rtcp.FullIntraRequest); ok {
				if got := fir.FIR[0].SequenceNumber; got != uint8(2) {
					t.Fatalf("fir.FIR[0].SequenceNumber = %v, want %v", got, uint8(2))
				}
			}
		})
	}
}

// UDP without a server RTCP port: nothing is sent, and nothing panics
func TestRequestKeyframeRTCPNoUDPPort(t *testing.T) {
	conn := &Conn{Keyframe: KeyframePLI, Transport: "udp"}
	conn.keyframeSSRC.Store(0x1234)
	if err := conn.requestKeyframeRTCP(); err != nil {
		t.Fatal(err)
	}
	if got := conn.keyframeNext.Load(); got != 0 {
		t.Fatalf("conn.keyframeNext.Load() = %v, want %v", got, 0)
	}
}

// UniFi Protect RTSP servers auto-enable KeyframeReSETUP unless explicitly
// overridden or disabled with #keyframe=0.
func TestAutoKeyframeUniFiProtect(t *testing.T) {
	for _, tc := range []struct {
		name         string
		server       string
		initial      string
		wantKeyframe string
		wantHelper   []string
	}{
		{
			name:         "unifi_auto_enabled",
			server:       unifiProtectServer,
			initial:      "",
			wantKeyframe: KeyframeReSETUP,
			wantHelper:   []string{MethodDescribe, MethodSetup, MethodTeardown},
		},
		{
			name:         "unifi_explicit_disable",
			server:       unifiProtectServer,
			initial:      KeyframeNone,
			wantKeyframe: KeyframeNone,
		},
		{
			name:         "unifi_explicit_override",
			server:       unifiProtectServer,
			initial:      KeyframeRePLAY,
			wantKeyframe: KeyframeRePLAY,
			wantHelper:   []string{MethodDescribe, MethodSetup, MethodPlay, MethodTeardown},
		},
		{
			name:         "other_server_unchanged",
			server:       "Other Media Server",
			initial:      "",
			wantKeyframe: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			camera := newKeyframeCamera(t)
			camera.server = tc.server

			conn := NewClient(camera.uri)
			conn.Keyframe = tc.initial
			if err := conn.Dial(); err != nil {
				t.Fatal(err)
			}
			if err := conn.Describe(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.conn.Close() })

			if got := conn.Keyframe; got != tc.wantKeyframe {
				t.Fatalf("conn.Keyframe = %q, want %q", got, tc.wantKeyframe)
			}

			var track *core.Receiver
			for _, media := range conn.Medias {
				if media.Kind == core.KindVideo {
					var err error
					track, err = conn.GetTrack(media, media.Codecs[0])
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if track == nil {
				t.Fatal("video track = nil, want non-nil")
			}

			main := len(camera.sessions())
			sender := core.NewSender(nil, track.Codec)
			sender.Bind(track)
			sender.RequestKeyframe()

			if len(tc.wantHelper) > 0 {
				camera.waitClosed(t)
				if got := camera.sessions()[main:]; !slices.Equal(got, tc.wantHelper) {
					t.Fatalf("camera.sessions()[main:] = %v, want %v", got, tc.wantHelper)
				}
			} else {
				time.Sleep(100 * time.Millisecond)
				if got := len(camera.sessions()); got != main {
					t.Fatalf("len(camera.sessions()) = %v, want %v", got, main)
				}
			}
		})
	}
}

func TestAutoKeyframeUniFiProtectAfterRedirect(t *testing.T) {
	target := newKeyframeCamera(t)
	target.server = unifiProtectServer
	camera := newKeyframeCamera(t)
	camera.redirect = target.uri

	conn := NewClient(camera.uri)
	if err := conn.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := conn.Describe(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.conn.Close() })

	if got := conn.Keyframe; got != KeyframeReSETUP {
		t.Fatalf("conn.Keyframe = %q, want %q", got, KeyframeReSETUP)
	}
}
