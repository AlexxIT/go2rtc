package rtsp

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

const backchannelSDP = "v=0\r\n" +
	"o=- 1 1 IN IP4 0.0.0.0\r\n" +
	"s=test\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"t=0 0\r\n" +
	"m=video 0 RTP/AVP 96\r\n" +
	"a=rtpmap:96 H264/90000\r\n" +
	"a=control:trackID=0\r\n" +
	"m=audio 0 RTP/AVP 0\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=control:trackID=1\r\n" +
	"a=sendonly\r\n"

// Use a different channel than the client requests (2) to ensure that
// the server's SETUP response, rather than the media index, controls RTP.
const fakeBackchannelChannel = 10

type fakeRTP struct {
	session int
	channel byte
	data    []byte
}

// fakeCamera - RTSP server that records the methods of each session
type fakeCamera struct {
	ln       net.Listener
	mu       sync.Mutex
	sessions [][]string
	played   chan int     // session index after PLAY
	rtp      chan fakeRTP // backchannel RTP received by the camera

	sdp         string
	rejectSetup int // session index that fails on SETUP, -1 for none

	// dahua models a Dahua doorbell. The first backchannel DESCRIBE holds the
	// speaker, and other sessions get 404 until it is released. A session
	// releases it slowly, only after it answers TEARDOWN. It plays the speaker
	// without PLAY, a second PLAY fails (500) and silences the speaker.
	dahua bool
	// closeOnTeardown closes the connection on TEARDOWN without an answer.
	closeOnTeardown bool
	// ignoreTeardown does not answer TEARDOWN and keeps the connection open.
	ignoreTeardown bool
	// noLateSetup refuses SETUP in a session that is already playing.
	noLateSetup bool

	holder int // session that holds the speaker, for dahua
}

func newFakeCamera(t *testing.T, rejectSetup int) *fakeCamera {
	return newFakeCameraWithSDP(t, rejectSetup, backchannelSDP)
}

func newFakeCameraWithSDP(t *testing.T, rejectSetup int, sdp string) *fakeCamera {
	return startFakeCamera(t, &fakeCamera{rejectSetup: rejectSetup, sdp: sdp})
}

func startFakeCamera(t *testing.T, cam *fakeCamera) *fakeCamera {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}

	cam.ln = ln
	cam.played = make(chan int, 10)
	cam.rtp = make(chan fakeRTP, 10)
	cam.holder = -1
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			cam.mu.Lock()
			cam.sessions = append(cam.sessions, nil)
			i := len(cam.sessions) - 1
			cam.mu.Unlock()
			go cam.handle(conn, i)
		}
	}()
	return cam
}

func (cam *fakeCamera) methods(i int) []string {
	cam.mu.Lock()
	defer cam.mu.Unlock()
	return append([]string{}, cam.sessions[i]...)
}

// hold gives the speaker to a session, unless another session holds it.
func (cam *fakeCamera) hold(i int) bool {
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if cam.holder >= 0 && cam.holder != i {
		return false
	}
	cam.holder = i
	return true
}

func (cam *fakeCamera) release(i int) {
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if cam.holder == i {
		cam.holder = -1
	}
}

func (cam *fakeCamera) handle(conn net.Conn, i int) {
	defer conn.Close()
	defer cam.release(i)
	r := bufio.NewReader(conn)

	var plays int // PLAY requests in this session

	for {
		b, err := r.Peek(1)
		if err != nil {
			return
		}

		if b[0] == '$' {
			header := make([]byte, 4)
			if _, err = io.ReadFull(r, header); err != nil {
				return
			}
			data := make([]byte, int(header[2])<<8|int(header[3]))
			if _, err = io.ReadFull(r, data); err != nil {
				return
			}
			// the speaker is silent after a failed second PLAY
			if !cam.dahua || plays < 2 {
				cam.rtp <- fakeRTP{session: i, channel: header[1], data: data}
			}
			continue
		}

		req, err := tcp.ReadRequest(r)
		if err != nil {
			return
		}

		cam.mu.Lock()
		cam.sessions[i] = append(cam.sessions[i], req.Method)
		cam.mu.Unlock()

		if req.Method == MethodTeardown && cam.closeOnTeardown {
			return
		}
		if req.Method == MethodTeardown && cam.ignoreTeardown {
			continue
		}

		res := "RTSP/1.0 200 OK\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n"
		switch {
		case req.Method == MethodSetup && i == cam.rejectSetup:
			res = "RTSP/1.0 453 Not Enough Bandwidth\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n\r\n"
		case req.Method == MethodSetup && plays > 0 && cam.noLateSetup:
			res = "RTSP/1.0 455 Method Not Valid in This State\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n\r\n"
		case req.Method == MethodPlay && cam.dahua && plays > 0:
			res = "RTSP/1.0 500 Internal Server Error\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n\r\n"
		case req.Method == MethodDescribe:
			if cam.dahua && strings.Contains(req.Header.Get("Require"), "backchannel") && !cam.hold(i) {
				res = "RTSP/1.0 404 Not Found\r\nCSeq: " + req.Header.Get("CSeq") + "\r\n\r\n"
				break
			}
			res += "Content-Type: application/sdp\r\nContent-Length: " +
				strconv.Itoa(len(cam.sdp)) + "\r\n\r\n" + cam.sdp
		case req.Method == MethodSetup:
			transport := req.Header.Get("Transport")
			if strings.HasSuffix(req.URL.Path, "trackID=1") {
				transport = "RTP/AVP/TCP;unicast;interleaved=" +
					strconv.Itoa(fakeBackchannelChannel) + "-" + strconv.Itoa(fakeBackchannelChannel+1)
			}
			res += "Session: " + strconv.Itoa(i+1) + ";timeout=60\r\nTransport: " + transport + "\r\n\r\n"
		case req.Method == MethodTeardown && cam.dahua:
			time.Sleep(50 * time.Millisecond) // slow to release the speaker
			cam.release(i)
			res += "\r\n"
		default:
			res += "\r\n"
		}
		if _, err = conn.Write([]byte(res)); err != nil {
			return
		}

		if req.Method == MethodPlay {
			plays++
			cam.played <- i
		}
	}
}

func (cam *fakeCamera) sessionCount() int {
	cam.mu.Lock()
	defer cam.mu.Unlock()
	return len(cam.sessions)
}

func waitPlayed(t *testing.T, cam *fakeCamera) int {
	select {
	case i := <-cam.played:
		return i
	case <-time.After(5 * time.Second):
		t.Fatal("PLAY timeout")
	}
	return -1
}

// waitBackchannelRTP verifies the negotiated channel on the wire, including
// which RTSP session carries the packet. Retry while PLAY is being processed.
func waitBackchannelRTP(t *testing.T, cam *fakeCamera, mic *core.Receiver, session int) {
	t.Helper()

	for seq := range uint16(200) {
		mic.WriteRTP(&rtp.Packet{
			Header:  rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: uint32(seq) * 160},
			Payload: make([]byte, 160),
		})

		select {
		case frame := <-cam.rtp:
			if frame.session != session || frame.channel != fakeBackchannelChannel {
				t.Fatalf("RTP session/channel = %d/%d, want %d/%d", frame.session, frame.channel, session, fakeBackchannelChannel)
			}
			var packet rtp.Packet
			if err := packet.Unmarshal(frame.data); err != nil {
				t.Fatal(err)
			}
			if got := len(packet.Payload); got != 160 {
				t.Fatalf("payload size = %d, want 160", got)
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatal("backchannel RTP timeout")
}

// TestBackchannelSeparateSession - adding a backchannel to a playing stream
// should not reconnect the main session (no glitch in the video)
func TestBackchannelSeparateSession(t *testing.T) {
	cam := newFakeCamera(t, -1)
	defer cam.ln.Close()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	client.Backchannel = true

	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}

	medias := client.GetMedias()
	if got := len(medias); got != 2 {
		t.Fatalf("len(medias) = %v, want %v", got, 2)
	}
	video, backchannel := medias[0], medias[1]
	if got := video.Direction; got != core.DirectionRecvonly {
		t.Fatalf("video.Direction = %q, want %q", got, core.DirectionRecvonly)
	}
	if got := backchannel.Direction; got != core.DirectionSendonly {
		t.Fatalf("backchannel.Direction = %q, want %q", got, core.DirectionSendonly)
	}

	// 1. Start the stream with video only
	_, err := client.GetTrack(video, video.Codecs[0])
	if err != nil {
		t.Fatal(err)
	}

	go func() { _ = client.Start() }()
	defer client.Stop()

	if got := waitPlayed(t, cam); got != 0 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 0)
	}

	// 2. Enable backchannel while playing
	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}

	if got := waitPlayed(t, cam); got != 1 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 1)
	}

	// main session is not interrupted
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(0) = %v, want %v", got, want)
	}
	// backchannel session only setups the backchannel media
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(1); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(1) = %v, want %v", got, want)
	}

	// 3. Audio must use the channel negotiated in the separate session.
	waitBackchannelRTP(t, cam, mic, 1)

	// Cleanup must leave a session with an attached microphone running.
	client.StopUnusedTracks()
	if client.backchannel == nil {
		t.Fatal("active backchannel session was stopped")
	}

	// 4. Disconnect the microphone without stopping the video session.
	mic.Close()
	client.StopUnusedTracks()
	client.StopUnusedTracks() // safe to call again

	deadline := time.Now().Add(time.Second)
	for !slices.Equal(cam.methods(1), []string{MethodDescribe, MethodSetup, MethodPlay, MethodTeardown}) {
		if !time.Now().Before(deadline) {
			t.Fatalf("backchannel was not released: %v", cam.methods(1))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if client.backchannel != nil {
		t.Fatal("backchannel session was not cleared")
	}

	// 5. A new microphone gets a new session without reconnecting video.
	mic2 := core.NewReceiver(mic.Media, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic2); err != nil {
		t.Fatal(err)
	}
	if got := waitPlayed(t, cam); got != 2 {
		t.Fatalf("waitPlayed(t, cam) = %v, want 2", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("main session changed: %v, want %v", got, want)
	}

	// 6. A new microphone can arrive before stream cleanup runs.
	mic2.Close()
	mic3 := core.NewReceiver(mic.Media, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic3); err != nil {
		t.Fatal(err)
	}
	if got := waitPlayed(t, cam); got != 3 {
		t.Fatalf("waitPlayed(t, cam) = %v, want 3", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("main session changed: %v, want %v", got, want)
	}
	deadline = time.Now().Add(time.Second)
	for !slices.Equal(cam.methods(2), []string{MethodDescribe, MethodSetup, MethodPlay, MethodTeardown}) {
		if !time.Now().Before(deadline) {
			t.Fatalf("previous backchannel was not released: %v", cam.methods(2))
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 7. Stop closes the main session and the new backchannel session.
	if err := client.Stop(); err != nil {
		t.Fatal(err)
	}
	{
		check := func() bool {
			return len(cam.methods(0)) == 4 && len(cam.methods(3)) == 4
		}
		deadline := time.Now().Add(time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v; %v", time.Second, cam.methods(3))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if got := cam.methods(0)[len(cam.methods(0))-1]; got != MethodTeardown {
		t.Fatalf("cam.methods(0)[len(cam.methods(0))-1] = %q, want %q", got, MethodTeardown)
	}
	if got := cam.methods(3)[3]; got != MethodTeardown {
		t.Fatalf("cam.methods(3)[3] = %q, want %q", got, MethodTeardown)
	}
}

// TestBackchannelFallback - camera doesn't accept a separate backchannel session,
// so the main session is reconnected with the backchannel (old behaviour)
func TestBackchannelFallback(t *testing.T) {
	cam := newFakeCamera(t, 1)
	defer cam.ln.Close()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	client.Backchannel = true

	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}

	video, backchannel := client.GetMedias()[0], client.GetMedias()[1]

	_, err := client.GetTrack(video, video.Codecs[0])
	if err != nil {
		t.Fatal(err)
	}

	go func() { _ = client.Start() }()
	defer client.Stop()

	if got := waitPlayed(t, cam); got != 0 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 0)
	}

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}

	// main session is played again after reconnect with video and backchannel
	if got := waitPlayed(t, cam); got != 2 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 2)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(2); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(2) = %v, want %v", got, want)
	}
	if got := client.backchannel; got != nil {
		t.Fatalf("client.backchannel = %v, want nil", got)
	}

	// A subsequent microphone should reuse the transport in the main session.
	oldSender := client.Senders[0]
	mic.Close()
	client.StopUnusedTracks()
	if got := len(client.Senders); got != 0 {
		t.Fatalf("len(client.Senders) = %d, want 0", got)
	}
	if got := oldSender.State(); got != "closed" {
		t.Fatalf("oldSender.State() = %q, want closed", got)
	}
	mic2 := core.NewReceiver(mic.Media, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic2); err != nil {
		t.Fatal(err)
	}
	if got := client.state.Load(); got != StatePlay {
		t.Fatalf("state = %v, want PLAY", got)
	}
	cam.mu.Lock()
	sessions := len(cam.sessions)
	cam.mu.Unlock()
	if sessions != 3 {
		t.Fatalf("sessions = %d, want 3", sessions)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(2); !slices.Equal(got, want) {
		t.Fatalf("main session changed: %v, want %v", got, want)
	}

	// The reused transport must use the server's channel in the main session.
	waitBackchannelRTP(t, cam, mic2, 2)

	// Cleanup must keep an attached sender and its transport.
	activeSender := client.Senders[0]
	client.StopUnusedTracks()
	if len(client.Senders) != 1 || client.Senders[0] != activeSender {
		t.Fatal("active sender was removed")
	}

	// A new microphone may arrive before StopUnusedTracks is called.
	mic2.Close()
	mic3 := core.NewReceiver(mic.Media, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic3); err != nil {
		t.Fatal(err)
	}
	if len(client.Senders) != 1 || client.Senders[0] == activeSender {
		t.Fatal("detached sender was not replaced")
	}
	if got := activeSender.State(); got != "closed" {
		t.Fatalf("activeSender.State() = %q, want closed", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(2); !slices.Equal(got, want) {
		t.Fatalf("main session changed: %v, want %v", got, want)
	}

	// failed backchannel session and old main session are closed
	{
		check := func() bool {
			return slices.Equal(cam.methods(1), []string{MethodDescribe, MethodSetup, MethodTeardown}) &&
				slices.Equal(cam.methods(0), []string{MethodDescribe, MethodSetup, MethodPlay, MethodTeardown})
		}
		deadline := time.Now().Add(time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v; %v %v", time.Second, cam.methods(0), cam.methods(1))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// TestBackchannelReconnectWaitsTeardown - the camera allows one backchannel
// session and is slow to release it, so the reconnect must wait for the answer
// to TEARDOWN before it asks for the backchannel again.
func TestBackchannelReconnectWaitsTeardown(t *testing.T) {
	cam := startFakeCamera(t, &fakeCamera{rejectSetup: -1, sdp: backchannelSDP, dahua: true})
	defer cam.ln.Close()

	client, backchannel := playingClient(t, cam, false)
	defer client.Stop()

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}

	// session 1 is the refused backchannel session, session 2 is the reconnect
	if got := waitPlayed(t, cam); got != 2 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 2)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(2); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(2) = %v, want %v", got, want)
	}
	waitBackchannelRTP(t, cam, mic, 2)
}

// TestGetTrackReconnectWaitsTeardown - a second consumer asks for a track that
// the first one did not, while the session plays. The reconnect must wait for
// the answer to TEARDOWN, because the camera allows one backchannel connection
// and is slow to release it.
func TestGetTrackReconnectWaitsTeardown(t *testing.T) {
	sdp := strings.Replace(backchannelSDP, "a=sendonly\r\n", "", 1) // the audio can be read
	cam := startFakeCamera(t, &fakeCamera{rejectSetup: -1, sdp: sdp, dahua: true})
	defer cam.ln.Close()

	client, audio := playingClient(t, cam, false)
	defer client.Stop()

	if _, err := client.GetTrack(audio, audio.Codecs[0]); err != nil {
		t.Fatal(err)
	}
	if got := waitPlayed(t, cam); got != 1 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 1)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(1); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(1) = %v, want %v", got, want)
	}
}

// TestBackchannelReconnectNoAnswer - a camera that does not answer TEARDOWN must
// not hold the reconnect: a closed connection ends the wait at once, and a
// silent camera ends it after a time limit.
func TestBackchannelReconnectNoAnswer(t *testing.T) {
	for _, tt := range []struct {
		name            string
		closeOnTeardown bool
		ignoreTeardown  bool
		limit           time.Duration
	}{
		{"closed", true, false, 500 * time.Millisecond},
		{"silent", false, true, 2 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cam := startFakeCamera(t, &fakeCamera{
				rejectSetup: 1, sdp: backchannelSDP,
				closeOnTeardown: tt.closeOnTeardown, ignoreTeardown: tt.ignoreTeardown,
			})
			defer cam.ln.Close()

			client, backchannel := playingClient(t, cam, false)
			defer client.Stop()

			mic := core.NewReceiver(
				&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
				&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
			)
			start := time.Now()
			if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); d > tt.limit {
				t.Fatalf("AddTrack took %v, want at most %v", d, tt.limit)
			}

			if got := waitPlayed(t, cam); got != 2 {
				t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 2)
			}
			waitBackchannelRTP(t, cam, mic, 2)
		})
	}
}

// TestBackchannelReconnectNoReader - Handle has stopped reading the socket, but
// the state is still PLAY. Nobody receives the answer to TEARDOWN, so the
// reconnect must not wait for it, but it still sends TEARDOWN.
func TestBackchannelReconnectNoReader(t *testing.T) {
	cam := newFakeCamera(t, 1)
	defer cam.ln.Close()

	client, backchannel := playingClient(t, cam, false)
	defer client.Stop()

	// break the read of Handle, the camera stays healthy
	deadline := time.Now().Add(2 * time.Second)
	for stopped := false; !stopped; {
		if !time.Now().Before(deadline) {
			t.Fatal("Handle did not stop")
		}

		client.stateMu.Lock()
		responses := client.responses
		client.stateMu.Unlock()

		_ = client.conn.SetReadDeadline(time.Now())
		select {
		case _, ok := <-responses: // closed when Handle returns
			stopped = !ok
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	start := time.Now()
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("AddTrack took %v, it waited for an answer that nobody reads", d)
	}

	deadline = time.Now().Add(time.Second)
	for !slices.Equal(cam.methods(0), []string{MethodDescribe, MethodSetup, MethodPlay, MethodTeardown}) {
		if !time.Now().Before(deadline) {
			t.Fatalf("cam.methods(0) = %v, want TEARDOWN at the end", cam.methods(0))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWriteRequestSequence - the keepalive and other writers send requests at
// the same time. Every request needs its own CSeq, because roundTrip matches
// the response by it.
func TestWriteRequestSequence(t *testing.T) {
	cam := newFakeCamera(t, -1)
	defer cam.ln.Close()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	defer client.Stop()

	var mu sync.Mutex
	seen := map[string]bool{}
	client.Listen(func(msg any) {
		if req, ok := msg.(*tcp.Request); ok {
			mu.Lock()
			seen[req.Header["CSeq"][0]] = true
			mu.Unlock()
		}
	})

	const writers, requests = 4, 100
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range requests {
				if err := client.WriteRequest(&tcp.Request{Method: MethodOptions, URL: client.URL}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()

	if len(seen) != writers*requests {
		t.Fatalf("distinct CSeq = %d, want %d", len(seen), writers*requests)
	}
}

// TestBackchannelSendCounter - two microphones share one RTSP session and send
// at the same time, so they must count the sent bytes without a data race.
func TestBackchannelSendCounter(t *testing.T) {
	cam := newFakeCamera(t, 1)
	defer cam.ln.Close()

	client, backchannel := playingClient(t, cam, false)
	defer client.Stop()

	mics := []*core.Receiver{
		core.NewReceiver(nil, backchannel.Codecs[0]),
		core.NewReceiver(nil, backchannel.Codecs[0]),
	}
	for _, mic := range mics {
		if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
			t.Fatal(err)
		}
	}
	// the camera played the reconnected main session
	if got := waitPlayed(t, cam); got != 2 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 2)
	}

	var wire atomic.Int64 // bytes of the interleaved frames that reached the camera
	go func() {
		for frame := range cam.rtp {
			if frame.session == 2 && frame.channel == fakeBackchannelChannel {
				wire.Add(int64(4 + len(frame.data)))
			}
		}
	}()

	var wg sync.WaitGroup
	for _, mic := range mics {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seq := range uint16(300) {
				mic.WriteRTP(&rtp.Packet{
					Header:  rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: uint32(seq) * 160},
					Payload: make([]byte, 160),
				})
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()

	// wait until the camera has received everything, and the counter caught up
	var last int64
	deadline := time.Now().Add(5 * time.Second)
	for {
		time.Sleep(100 * time.Millisecond)
		got := wire.Load()
		client.writeMu.Lock()
		sent := client.Send
		client.writeMu.Unlock()
		if got > 0 && got == last && int64(sent) == got {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("Send = %d, the camera received %d", sent, got)
		}
		last = got
	}
}

// TestBackchannelNoPlay - a camera that plays the speaker without PLAY and fails
// a second PLAY. The speaker is set up in the playing session: no separate
// session, no reconnect, no PLAY.
func TestBackchannelNoPlay(t *testing.T) {
	cam := startFakeCamera(t, &fakeCamera{rejectSetup: -1, sdp: backchannelSDP, dahua: true})
	defer cam.ln.Close()

	client, backchannel := playingClient(t, cam, true)
	defer client.Stop()

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}
	if got := cam.sessionCount(); got != 1 {
		t.Fatalf("sessions = %d, want 1", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay, MethodSetup}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(0) = %v, want %v", got, want)
	}
	waitBackchannelRTP(t, cam, mic, 0)

	// the next microphone reuses the SETUP
	mic.Close()
	mic2 := core.NewReceiver(mic.Media, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic2); err != nil {
		t.Fatal(err)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay, MethodSetup}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(0) = %v, want %v", got, want)
	}
	waitBackchannelRTP(t, cam, mic2, 0)
}

// TestBackchannelNoPlayRefused - the camera refuses SETUP in the playing
// session, so the main session is reconnected, still without a separate session.
func TestBackchannelNoPlayRefused(t *testing.T) {
	cam := startFakeCamera(t, &fakeCamera{rejectSetup: -1, sdp: backchannelSDP, noLateSetup: true})
	defer cam.ln.Close()

	client, backchannel := playingClient(t, cam, true)
	defer client.Stop()

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}
	if got := waitPlayed(t, cam); got != 1 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 1)
	}
	if got := cam.sessionCount(); got != 2 {
		t.Fatalf("sessions = %d, want 2", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay, MethodSetup, MethodTeardown}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(0) = %v, want %v", got, want)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup, MethodPlay}, cam.methods(1); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(1) = %v, want %v", got, want)
	}
	waitBackchannelRTP(t, cam, mic, 1)
}

// TestBackchannelNoPlayUDP - the option does not apply to UDP transport, so the
// backchannel still goes through the separate session.
func TestBackchannelNoPlayUDP(t *testing.T) {
	cam := newFakeCamera(t, -1)
	defer cam.ln.Close()

	client, backchannel := playingClientWith(t, cam, func(c *Conn) {
		c.NoPlay = true
		c.Transport = "udp"
	})
	defer client.Stop()

	mic := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
	)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}
	if got := cam.sessionCount(); got != 2 {
		t.Fatalf("sessions = %d, want 2", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(0); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(0) = %v, want %v", got, want)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodPlay}, cam.methods(1); !slices.Equal(got, want) {
		t.Fatalf("cam.methods(1) = %v, want %v", got, want)
	}
}

// playingClient starts the video of the camera and returns its backchannel media.
func playingClient(t *testing.T, cam *fakeCamera, noPlay bool) (*Conn, *core.Media) {
	t.Helper()
	return playingClientWith(t, cam, func(c *Conn) { c.NoPlay = noPlay })
}

// playingClientWith is playingClient with more options of the client.
func playingClientWith(t *testing.T, cam *fakeCamera, options func(*Conn)) (*Conn, *core.Media) {
	t.Helper()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	client.Backchannel = true
	options(client)
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}

	video, backchannel := client.GetMedias()[0], client.GetMedias()[1]
	if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
		t.Fatal(err)
	}

	go func() { _ = client.Start() }()

	if got := waitPlayed(t, cam); got != 0 {
		t.Fatalf("waitPlayed(t, cam) = %v, want %v", got, 0)
	}
	return client, backchannel
}

// Reconnect must not restore transports for detached senders, even if the
// stream has not yet called StopUnusedTracks.
func TestReconnectUnusedSenders(t *testing.T) {
	cam := newFakeCamera(t, -1)
	defer cam.ln.Close()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	client.Backchannel = true
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	defer client.Stop()
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}

	video, backchannel := client.GetMedias()[0], client.GetMedias()[1]
	if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
		t.Fatal(err)
	}

	// Set up backchannel in the main session before PLAY.
	mic := core.NewReceiver(nil, backchannel.Codecs[0])
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic); err != nil {
		t.Fatal(err)
	}
	sender := client.Senders[0]
	mic2 := core.NewReceiver(nil, mic.Codec)
	if err := client.AddTrack(backchannel, backchannel.Codecs[0], mic2); err != nil {
		t.Fatal(err)
	}
	activeSender := client.Senders[1]

	// Simulate the previous session having received its PLAY response.
	client.playOK.Store(true)

	// Both microphones share one RTSP transport. Reconnect must restore it
	// once, while keeping both senders attached.
	if err := client.Reconnect(); err != nil {
		t.Fatal(err)
	}
	if client.playOK.Load() {
		t.Fatal("new session inherited the previous PLAY response")
	}
	if !slices.Equal(client.Senders, []*core.Sender{sender, activeSender}) {
		t.Fatal("reconnect did not retain both active senders")
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup}, cam.methods(1); !slices.Equal(got, want) {
		t.Fatalf("reconnect methods = %v, want %v", got, want)
	}

	// Only the remaining microphone should be restored on reconnect.
	mic.Close()
	if err := client.Reconnect(); err != nil {
		t.Fatal(err)
	}
	if len(client.Senders) != 1 || client.Senders[0] != activeSender {
		t.Fatal("reconnect did not retain only the active sender")
	}
	if got := sender.State(); got != "closed" {
		t.Fatalf("sender.State() = %q, want closed", got)
	}
	if want, got := []string{MethodDescribe, MethodSetup, MethodSetup}, cam.methods(2); !slices.Equal(got, want) {
		t.Fatalf("reconnect methods = %v, want %v", got, want)
	}

	// The next session needs only video, not the unused backchannel.
	mic2.Close()
	if err := client.Reconnect(); err != nil {
		t.Fatal(err)
	}
	if got := len(client.Senders); got != 0 {
		t.Fatalf("len(client.Senders) = %d, want 0", got)
	}
	if got := activeSender.State(); got != "closed" {
		t.Fatalf("activeSender.State() = %q, want closed", got)
	}
	if _, ok := client.setupChannels[backchannel]; ok {
		t.Fatal("unused backchannel transport was restored")
	}
	if want, got := []string{MethodDescribe, MethodSetup}, cam.methods(3); !slices.Equal(got, want) {
		t.Fatalf("reconnect methods = %v, want %v", got, want)
	}
}

// A negotiated channel belongs to one RTSP session, not to the Conn itself.
func TestSetupChannelsReset(t *testing.T) {
	for _, tt := range []struct {
		name  string
		reset func(*Conn) error
	}{
		{"Teardown", (*Conn).Teardown},
		{"Close", (*Conn).Close},
		{"Dial", func(c *Conn) error {
			// Close the underlying socket without clearing RTSP state. This
			// isolates Dial's reset from the reset performed by Close.
			if err := c.conn.Close(); err != nil {
				return err
			}
			return c.Dial()
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cam := newFakeCamera(t, -1)
			defer cam.ln.Close()

			client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
			client.Backchannel = true
			if err := client.Dial(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.conn.Close() }()
			if err := client.Describe(); err != nil {
				t.Fatal(err)
			}
			media := client.GetMedias()[1]
			if _, err := client.SetupMedia(media); err != nil {
				t.Fatal(err)
			}
			if got, ok := client.setupChannels[media]; !ok || got != fakeBackchannelChannel {
				t.Fatalf("cached channel = %d, present = %t, want %d", got, ok, fakeBackchannelChannel)
			}
			if err := tt.reset(client); err != nil {
				t.Fatal(err)
			}
			if len(client.setupChannels) != 0 {
				t.Fatal("stale channels after session reset")
			}
		})
	}
}

func TestSetupChannelsFailedSetup(t *testing.T) {
	cam := newFakeCamera(t, 0)
	defer cam.ln.Close()

	client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
	client.Backchannel = true
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Describe(); err != nil {
		t.Fatal(err)
	}

	// A failed SETUP must not make AddTrack think the transport is ready.
	media := client.GetMedias()[1]
	if _, err := client.SetupMedia(media); err == nil {
		t.Fatal("SETUP should fail")
	}
	if _, ok := client.setupChannels[media]; ok {
		t.Fatal("failed SETUP was cached")
	}
}

func TestBackchannelTranscode(t *testing.T) {
	// Adding a microphone before PLAY uses the main session. Adding it
	// after PLAY exercises the independently negotiated backchannel.
	for _, separate := range []bool{false, true} {
		name := "main session"
		if separate {
			name = "separate session"
		}
		t.Run(name, func(t *testing.T) {
			cam := newFakeCamera(t, -1)
			defer cam.ln.Close()
			client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
			client.Backchannel = true
			if err := client.Dial(); err != nil {
				t.Fatal(err)
			}
			defer client.Stop()
			if err := client.Describe(); err != nil {
				t.Fatal(err)
			}
			video, audio := client.Medias[0], client.Medias[1]
			if video.AllowTranscode || !audio.AllowTranscode {
				t.Fatal("only outgoing audio should enable transcoding")
			}
			if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
				t.Fatal(err)
			}
			if separate {
				go func() { _ = client.Start() }()
				if got := waitPlayed(t, cam); got != 0 {
					t.Fatalf("initial PLAY session = %d", got)
				}
			}
			// The fake camera advertises PCMU/8000, not this PCM format.
			mic := core.NewReceiver(nil, &core.Codec{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW})
			if err := client.AddTrack(audio, audio.Codecs[0], mic); err != nil {
				t.Fatal(err)
			}
			wantSession := 1
			if !separate {
				wantSession = 0
				go func() { _ = client.Start() }()
			}
			if got := waitPlayed(t, cam); got != wantSession {
				t.Fatalf("PLAY session = %d, want %d", got, wantSession)
			}
			// Send 20 ms of PCM16 silence per packet. Retry until PLAY is
			// processed and check the converted RTP on the camera side.
			for seq := range uint16(200) {
				mic.Input(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: seq}, Payload: make([]byte, 640)})
				select {
				case frame := <-cam.rtp:
					var packet rtp.Packet
					if err := packet.Unmarshal(frame.data); err != nil {
						t.Fatal(err)
					}
					if frame.session != wantSession || frame.channel != fakeBackchannelChannel || packet.PayloadType != 0 || len(packet.Payload) != 160 {
						t.Fatalf("unexpected backchannel packet: session=%d channel=%d PT=%d size=%d", frame.session, frame.channel, packet.PayloadType, len(packet.Payload))
					}
					for _, b := range packet.Payload {
						if b != 0xff {
							t.Fatal("expected PCMU silence")
						}
					}
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
			t.Fatal("backchannel RTP timeout")
		})
	}
}

func TestG722Backchannel(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	narrow := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	wideSDP := strings.Replace(backchannelSDP, "m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000", "m=audio 0 RTP/AVP 9\r\na=rtpmap:9 G722/8000", 1)
	for _, tt := range []struct {
		src, dst *core.Codec
		sdp      string
		payload  []byte
	}{
		{narrow, wide, wideSDP, bytes.Repeat([]byte{0xff}, 160)},
		{wide, narrow, backchannelSDP, bytes.Repeat([]byte{0x55}, 160)},
	} {
		for _, separate := range []bool{false, true} {
			name := tt.src.Name + " to " + tt.dst.Name + "/main"
			if separate {
				name = tt.src.Name + " to " + tt.dst.Name + "/separate"
			}
			t.Run(name, func(t *testing.T) {
				cam := newFakeCameraWithSDP(t, -1, tt.sdp)
				defer cam.ln.Close()
				client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
				client.Backchannel = true
				if err := client.Dial(); err != nil {
					t.Fatal(err)
				}
				defer client.Stop()
				if err := client.Describe(); err != nil {
					t.Fatal(err)
				}
				video, audio := client.Medias[0], client.Medias[1]
				if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
					t.Fatal(err)
				}
				if separate {
					go func() { _ = client.Start() }()
					if got := waitPlayed(t, cam); got != 0 {
						t.Fatalf("initial PLAY session = %d", got)
					}
				}
				dst := transcode.MatchCodec(audio, tt.src)
				if dst == nil || dst.Name != tt.dst.Name || dst.PayloadType != tt.dst.PayloadType {
					t.Fatalf("unexpected backchannel codec: %v", dst)
				}
				mic := core.NewReceiver(nil, tt.src)
				if err := client.AddTrack(audio, dst, mic); err != nil {
					t.Fatal(err)
				}
				wantSession := 1
				if !separate {
					wantSession = 0
					go func() { _ = client.Start() }()
				}
				if got := waitPlayed(t, cam); got != wantSession {
					t.Fatalf("PLAY session = %d, want %d", got, wantSession)
				}
				want := transcode.Bytes(dst, tt.src)(tt.payload)
				for seq := range uint16(200) {
					mic.Input(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: seq}, Payload: tt.payload})
					select {
					case frame := <-cam.rtp:
						var p rtp.Packet
						if err := p.Unmarshal(frame.data); err != nil {
							t.Fatal(err)
						}
						if frame.session != wantSession || frame.channel != fakeBackchannelChannel || p.PayloadType != dst.PayloadType || !bytes.Equal(p.Payload, want) {
							t.Fatalf("unexpected RTP: session=%d channel=%d PT=%d size=%d", frame.session, frame.channel, p.PayloadType, len(p.Payload))
						}
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
				t.Fatal("backchannel RTP timeout")
			})
		}
	}
}

func TestAACBackchannel(t *testing.T) {
	// The camera requires AAC-LC/16000, while the browser sends PCMU/8000.
	sdp := strings.Replace(backchannelSDP,
		"m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000",
		"m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/16000/1\r\na=fmtp:97 "+aac.FMTP+"1408", 1)

	for _, separate := range []bool{false, true} {
		name := "main"
		if separate {
			name = "separate"
		}
		t.Run(name, func(t *testing.T) {
			cam := newFakeCameraWithSDP(t, -1, sdp)
			defer cam.ln.Close()
			client := NewClient("rtsp://" + cam.ln.Addr().String() + "/stream")
			client.Backchannel = true
			if err := client.Dial(); err != nil {
				t.Fatal(err)
			}
			defer client.Stop()
			if err := client.Describe(); err != nil {
				t.Fatal(err)
			}
			video, audio := client.Medias[0], client.Medias[1]
			if _, err := client.GetTrack(video, video.Codecs[0]); err != nil {
				t.Fatal(err)
			}

			if separate {
				go func() { _ = client.Start() }()
				if got := waitPlayed(t, cam); got != 0 {
					t.Fatalf("initial PLAY session = %d", got)
				}
			}

			src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
			dst := transcode.MatchCodec(audio, src)
			if dst == nil || dst.Name != core.CodecAAC || dst.ClockRate != 16000 || dst.PayloadType != 97 {
				t.Fatalf("unexpected backchannel codec: %v", dst)
			}
			decoder, err := aac.NewDecoder(aac.LCConfig(dst))
			if err != nil {
				t.Fatal(err)
			}

			mic := core.NewReceiver(nil, src)
			if err := client.AddTrack(audio, dst, mic); err != nil {
				t.Fatal(err)
			}
			wantSession := 1
			if !separate {
				wantSession = 0
				go func() { _ = client.Start() }()
			}
			if got := waitPlayed(t, cam); got != wantSession {
				t.Fatalf("PLAY session = %d, want %d", got, wantSession)
			}

			// Check real RTP on the camera side, including the AU header and
			// decoded sample count. Each input packet contains 20 ms of G.711.
			var prev rtp.Packet
			var count int
			for seq := range uint16(200) {
				mic.Input(&rtp.Packet{
					Header:  rtp.Header{Version: 2, Marker: true, SequenceNumber: seq},
					Payload: bytes.Repeat([]byte{0xff}, 160),
				})
				select {
				case frame := <-cam.rtp:
					var p rtp.Packet
					if err := p.Unmarshal(frame.data); err != nil {
						t.Fatal(err)
					}
					if frame.session != wantSession || frame.channel != fakeBackchannelChannel ||
						p.PayloadType != 97 || !p.Marker || p.SSRC == 0 {
						t.Fatalf("unexpected RTP: session=%d channel=%d header=%+v", frame.session, frame.channel, p.Header)
					}
					if len(p.Payload) < 4 || binary.BigEndian.Uint16(p.Payload) != 16 ||
						int(binary.BigEndian.Uint16(p.Payload[2:])>>3) != len(p.Payload)-4 {
						t.Fatal("invalid AAC AU header")
					}
					samples, err := decoder.Decode(nil, p.Payload[4:])
					if err != nil || len(samples) != aac.AUTime {
						t.Fatalf("invalid AAC access unit: %v", err)
					}
					if count != 0 {
						if p.Timestamp-prev.Timestamp != aac.AUTime || p.SequenceNumber-prev.SequenceNumber != 1 || p.SSRC != prev.SSRC {
							t.Fatal("invalid AAC RTP clock or sequence")
						}
						return
					}
					prev = p
					count++
				case <-time.After(20 * time.Millisecond):
				}
			}
			t.Fatal("AAC backchannel RTP timeout")
		})
	}
}
