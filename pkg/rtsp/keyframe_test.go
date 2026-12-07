package rtsp

import (
	"bufio"
	"io"
	"math"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtcp"
	"github.com/stretchr/testify/require"
)

// keyframeCamera records the methods of all sessions
type keyframeCamera struct {
	uri      string
	redirect string // answer DESCRIBE with a redirect to this URI

	mu      sync.Mutex
	methods []string
	closed  chan struct{} // one value per closed connection
}

func newKeyframeCamera(t *testing.T) *keyframeCamera {
	ln, err := net.Listen("tcp", "localhost:0")
	require.Nil(t, err)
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
	require.Equal(t, []string{MethodDescribe, MethodSetup, MethodTeardown}, camera.sessions())

	// RequestKeyframe is synchronous, so wg.Wait also joins the helper session.
	next := conn.keyframeNext.Load()
	require.NotEqual(t, int64(math.MaxInt64), next)
	conn.RequestKeyframe()
	require.Equal(t, next, conn.keyframeNext.Load())
	require.Len(t, camera.sessions(), 3)

	// a request after the interval starts the next session
	conn.keyframeNext.Store(0)
	conn.RequestKeyframe()
	camera.waitClosed(t)
	require.Len(t, camera.sessions(), 6)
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
		require.Nil(t, conn.Dial())
		require.Nil(t, conn.Describe())
		t.Cleanup(func() { _ = conn.conn.Close() })

		var track *core.Receiver
		for _, media := range conn.Medias {
			if media.Kind == tc.kind {
				var err error
				track, err = conn.GetTrack(media, media.Codecs[0])
				require.Nil(t, err)
			}
		}
		require.NotNil(t, track)
		main := len(camera.sessions()) // DESCRIBE, SETUP of the main session

		sender := core.NewSender(nil, track.Codec)
		sender.Bind(track)
		sender.RequestKeyframe()

		if tc.helper {
			camera.waitClosed(t)
			require.Equal(t, []string{MethodDescribe, MethodSetup, MethodTeardown}, camera.sessions()[main:])
		} else {
			time.Sleep(100 * time.Millisecond)
			require.Len(t, camera.sessions(), main, "%s %s", tc.keyframe, tc.kind)
		}
	}
}

func TestRequestKeyframeError(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	require.Nil(t, err)
	uri := "rtsp://" + ln.Addr().String() + "/stream"
	require.Nil(t, ln.Close()) // connection refused

	conn := NewClient(uri)
	conn.Keyframe = KeyframeReSETUP

	msg := make(chan any, 1)
	conn.Listen(func(m any) { msg <- m })

	conn.RequestKeyframe()

	select {
	case m := <-msg:
		require.Contains(t, m, "RTSP keyframe")
	case <-time.After(5 * time.Second):
		t.Fatal("no error")
	}
}

// A read error must release the keyframe request so it can be retried.
func TestRequestKeyframeReadError(t *testing.T) {
	t.Parallel()

	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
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

		require.NoError(t, ln.SetDeadline(time.Now().Add(5*time.Second)))
		peer, err := ln.Accept()
		require.NoError(t, err)
		defer peer.Close()
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
		req, err := tcp.ReadRequest(bufio.NewReader(peer))
		require.NoError(t, err)
		require.Equal(t, MethodDescribe, req.Method)
		require.NoError(t, peer.Close()) // close without sending a response

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("keyframe request did not return after read error")
		}

		require.Equal(t, "RTSP keyframe: EOF", msg)
		next := conn.keyframeNext.Load()
		require.Positive(t, next)
		require.NotEqual(t, int64(math.MaxInt64), next)
	}
}

// the main session followed a redirect, the helper uses the final location
func TestRequestKeyframeAfterRedirect(t *testing.T) {

	target := newKeyframeCamera(t)
	camera := newKeyframeCamera(t)
	camera.redirect = target.uri

	conn := NewClient(camera.uri)
	conn.Keyframe = KeyframeReSETUP
	require.Nil(t, conn.Dial())
	require.Nil(t, conn.Describe()) // redirected to target
	t.Cleanup(func() { _ = conn.conn.Close() })

	conn.RequestKeyframe()

	target.waitClosed(t)
	require.Equal(t, []string{MethodDescribe, MethodDescribe, MethodSetup, MethodTeardown}, target.sessions())
	require.Equal(t, []string{MethodDescribe}, camera.sessions())
}

// readRTCP reads one interleaved frame and returns its channel and RTCP packet
func readRTCP(t *testing.T, r io.Reader) (byte, rtcp.Packet) {
	head := make([]byte, 4)
	_, err := io.ReadFull(r, head)
	require.NoError(t, err)
	require.Equal(t, byte('$'), head[0])
	b := make([]byte, int(head[2])<<8|int(head[3]))
	_, err = io.ReadFull(r, b)
	require.NoError(t, err)
	pkts, err := rtcp.Unmarshal(b)
	require.NoError(t, err)
	require.Len(t, pkts, 1)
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
			require.Error(t, err)
			_ = camera.SetReadDeadline(time.Time{})

			conn.keyframeSSRC.Store(0x1234)
			conn.keyframeNext.Store(0)
			go conn.RequestKeyframe()
			channel, pkt := readRTCP(t, r)
			require.Equal(t, byte(3), channel) // RTCP channel of the track

			switch p := pkt.(type) {
			case *rtcp.PictureLossIndication:
				require.Equal(t, KeyframePLI, mode)
				require.Equal(t, uint32(0x1234), p.MediaSSRC)
			case *rtcp.FullIntraRequest:
				require.Equal(t, KeyframeFIR, mode)
				require.Zero(t, p.MediaSSRC) // RFC 5104: the target is only in the FCI
				require.Equal(t, uint32(0x1234), p.FIR[0].SSRC)
				require.Equal(t, uint8(1), p.FIR[0].SequenceNumber)
			default:
				t.Fatalf("unexpected packet %T", pkt)
			}

			// a request right after is throttled
			conn.RequestKeyframe()
			_ = camera.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, err = r.ReadByte()
			require.Error(t, err)
			_ = camera.SetReadDeadline(time.Time{})

			// the next one after the interval gets a new FIR sequence number
			conn.keyframeNext.Store(0)
			go conn.RequestKeyframe()
			_, pkt = readRTCP(t, r)
			if fir, ok := pkt.(*rtcp.FullIntraRequest); ok {
				require.Equal(t, uint8(2), fir.FIR[0].SequenceNumber)
			}
		})
	}
}

// UDP without a server RTCP port: nothing is sent, and nothing panics
func TestRequestKeyframeRTCPNoUDPPort(t *testing.T) {
	conn := &Conn{Keyframe: KeyframePLI, Transport: "udp"}
	conn.keyframeSSRC.Store(0x1234)
	require.NoError(t, conn.requestKeyframeRTCP())
	require.Zero(t, conn.keyframeNext.Load())
}
