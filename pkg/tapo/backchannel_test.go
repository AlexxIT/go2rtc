package tapo

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

type fakeCamera struct {
	ln       net.Listener
	busy     atomic.Bool
	sessions atomic.Int32  // talk sessions granted
	audio    atomic.Int32  // audio parts received
	closed   chan struct{} // a talk connection was closed by the client
	conns    chan net.Conn // granted talk connections
}

func newFakeCamera(t *testing.T) *fakeCamera {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	cam := &fakeCamera{ln: ln, closed: make(chan struct{}, 10), conns: make(chan net.Conn, 10)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go cam.serve(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return cam
}

func (cam *fakeCamera) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)

	if _, err := http.ReadRequest(r); err != nil {
		return
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 401 Unauthorized\r\n"+
		`WWW-Authenticate: Digest realm="r", nonce="n", qop="auth"`+"\r\nContent-Length: 0\r\n\r\n")
	if _, err := http.ReadRequest(r); err != nil {
		return
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")

	tr := textproto.NewReader(r)
	readPart := func() (string, error) {
		if _, err := tr.ReadLine(); err != nil { // boundary
			return "", err
		}
		header, err := tr.ReadMIMEHeader()
		if err != nil {
			return "", err
		}
		size, _ := strconv.Atoi(header.Get("Content-Length"))
		if _, err = io.CopyN(io.Discard, r, int64(size)); err != nil {
			return "", err
		}
		return header.Get("Content-Type"), nil
	}

	if _, err := readPart(); err != nil {
		return
	}
	_, _ = tr.ReadLine() // request body ends with CRLF

	reply := `{"type":"response","seq":3,"params":{"error_code":0,"session_id":"1"}}`
	if cam.busy.Load() {
		reply = `{"type":"response","seq":3,"params":{"error_code":-52411,"session_id":"202"}}`
	}
	_, _ = io.WriteString(conn, "----device-stream-boundary--\r\nContent-Type: application/json\r\n\r\n"+
		reply+"\r\n----device-stream-boundary--\r\n")
	if cam.busy.Load() {
		return
	}

	cam.sessions.Add(1)
	cam.conns <- conn

	for {
		contentType, err := readPart()
		if err != nil {
			cam.closed <- struct{}{}
			return
		}
		if contentType == "audio/mp2t" {
			cam.audio.Add(1)
		}
	}
}

func newTalkClient(t *testing.T, cam *fakeCamera) (*Client, *core.Receiver) {
	u, err := url.Parse("tapo://admin:pass@" + cam.ln.Addr().String())
	require.NoError(t, err)

	conn1, conn1Peer := net.Pipe()
	t.Cleanup(func() { _ = conn1Peer.Close() })

	// session1 set means the stream already uses conn1, so talk gets its own connection
	c := &Client{url: u, conn1: conn1, session1: "stream", decrypt: func(b []byte) ([]byte, error) { return b, nil }}
	t.Cleanup(func() { _ = c.Stop() })

	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly}
	track := core.NewReceiver(nil, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000})
	require.NoError(t, c.AddTrack(media, nil, track))
	return c, track
}

func sendAudio(track *core.Receiver, n int) {
	for i := 0; i < n; i++ {
		track.Input(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i * 160)}, Payload: make([]byte, 160)})
		time.Sleep(5 * time.Millisecond)
	}
}

func waitFor(t *testing.T, ch chan struct{}) {
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}
}

func TestBackchannelBusy(t *testing.T) {
	cam := newFakeCamera(t)
	cam.busy.Store(true)

	u, err := url.Parse("tapo://admin:pass@" + cam.ln.Addr().String())
	require.NoError(t, err)
	conn1, conn1Peer := net.Pipe()
	defer conn1Peer.Close()
	c := &Client{url: u, conn1: conn1, session1: "stream", decrypt: func(b []byte) ([]byte, error) { return b, nil }}
	defer c.Stop()

	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly}
	track := core.NewReceiver(nil, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000})
	require.Error(t, c.AddTrack(media, nil, track))
}

func TestBackchannelReopenAfterCameraHangup(t *testing.T) {
	cam := newFakeCamera(t)
	_, track := newTalkClient(t, cam)

	sendAudio(track, 5)
	conn := <-cam.conns
	_ = conn.Close() // camera drops the talk session

	require.Eventually(t, func() bool {
		sendAudio(track, 1)
		return cam.sessions.Load() == 2
	}, 3*time.Second, 50*time.Millisecond)

	before := cam.audio.Load()
	sendAudio(track, 5)
	require.Eventually(t, func() bool { return cam.audio.Load() > before }, time.Second, 10*time.Millisecond)
}

func TestBackchannelReleaseWhenIdle(t *testing.T) {
	idle := talkIdleTimeout
	t.Cleanup(func() { talkIdleTimeout = idle })
	talkIdleTimeout = 200 * time.Millisecond

	cam := newFakeCamera(t)
	_, track := newTalkClient(t, cam)

	sendAudio(track, 5)
	waitFor(t, cam.closed)
	require.EqualValues(t, 1, cam.sessions.Load())

	// audio resumes: talk session is opened again
	sendAudio(track, 5)
	require.Eventually(t, func() bool { return cam.sessions.Load() == 2 }, time.Second, 10*time.Millisecond)
}
