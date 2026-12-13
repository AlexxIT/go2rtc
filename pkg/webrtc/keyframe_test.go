package webrtc

import (
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// TestKeyframeRequest - the browser asks for a keyframe with PLI and FIR, the
// request goes to the source of that track only
func TestKeyframeRequest(t *testing.T) {
	t.Parallel()

	api, err := NewAPI()
	if err != nil {
		t.Fatal(err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}

	conn := NewConn(pc)
	conn.Mode = core.ModePassiveConsumer
	defer conn.Close()

	browser, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()

	connected := make(chan struct{})
	browser.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			close(connected)
		}
	})

	for range 2 {
		_, err = browser.AddTransceiverFromKind(
			webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := conn.SetOffer(createOffer(t, browser)); err != nil {
		t.Fatal(err)
	}

	// one camera per track
	requests := map[string]chan struct{}{}
	for _, mid := range []string{"0", "1"} {
		media := conn.getMedia(mid, core.DirectionSendonly)
		if got := media; got == nil {
			t.Fatalf("media = %v, want non-nil", got)
		}
		codec := getCodec(media, core.CodecH264)
		if got := codec; got == nil {
			t.Fatalf("codec = %v, want non-nil", got)
		}

		camera := core.NewReceiver(
			&core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
			&core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96},
		)
		ch := make(chan struct{}, 100)
		camera.OnKeyframe(func() { ch <- struct{}{} })
		if err := conn.AddTrack(media, codec, camera); err != nil {
			t.Fatal(err)
		}

		requests[mid] = ch
	}

	answer, err := conn.GetCompleteAnswer(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}

	// no media is needed, the browser sends RTCP for the negotiated SSRC
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("connection timeout")
	}
	ssrc := map[string]uint32{}
	for mid := range requests {
		track := conn.GetSenderTrack(mid)
		{
			check := func() bool {
				track.mu.Lock()
				defer track.mu.Unlock()
				ssrc[mid] = track.ssrc
				return track.ssrc != 0
			}
			deadline := time.Now().Add(5 * time.Second)
			for !check() {
				if !time.Now().Before(deadline) {
					t.Fatalf("condition not met within %v", 5*time.Second)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}

	// RTCP is not retransmitted, so send until the camera is asked
	request := func(mid string, pkt rtcp.Packet) {
		for n := 0; ; n++ {
			if got := n; got >= 100 {
				t.Fatalf("n = %v, want < %v; %s", got, 100, fmt.Sprintf("no keyframe request for %T", pkt))
			}
			if err := browser.WriteRTCP([]rtcp.Packet{pkt}); err != nil {
				t.Fatal(err)
			}

			select {
			case <-requests[mid]:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	request("0", &rtcp.PictureLossIndication{MediaSSRC: ssrc["0"]})
	time.Sleep(50 * time.Millisecond)
	if got := len(requests["1"]); got != 0 {
		t.Fatalf("len(requests[\"1\"]) = %v, want %v; %v", got, 0, "PLI for track 0 asked the camera of track 1")
	}

	request("1", &rtcp.FullIntraRequest{FIR: []rtcp.FIREntry{{SSRC: ssrc["1"]}}})
}

// rtcpScript answers the RTCP reads of a real sender, inner is the reader of
// the connection
type rtcpScript func(b []byte, a interceptor.Attributes, inner interceptor.RTCPReader) (int, interceptor.Attributes, error)

func (s rtcpScript) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &scriptedRTCP{read: s}, nil
}

type scriptedRTCP struct {
	interceptor.NoOp
	read rtcpScript
}

func (s *scriptedRTCP) BindRTCPReader(inner interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		return s.read(b, a, inner)
	})
}

// newRTCPSender connects a sendonly track to a local peer and returns its
// sender, the factories wrap the RTCP reader of the sender in this order
func newRTCPSender(t *testing.T, track webrtc.TrackLocal, factories ...interceptor.Factory) (*webrtc.RTPSender, *webrtc.PeerConnection) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	registry := &interceptor.Registry{}
	for _, f := range factories {
		registry.Add(f)
	}
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})

	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(registry), webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	tr, err := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		t.Fatal(err)
	}

	remote, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })

	if err := remote.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: createOffer(t, pc)}); err != nil {
		t.Fatal(err)
	}
	answer, err := remote.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(remote)
	if err := remote.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	if err := pc.SetRemoteDescription(*remote.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	return tr.Sender(), pc
}

// readUntilClose runs readRTCP, closes the connection when drained is closed
// and waits until the loop ended
func readUntilClose(t *testing.T, sender *webrtc.RTPSender, pc *webrtc.PeerConnection, drained <-chan struct{}) {
	done := make(chan struct{})
	go func() {
		readRTCP(sender)
		close(done)
	}()
	select {
	case <-drained:
	case <-time.After(10 * time.Second):
		t.Fatal("RTCP script not read")
	}
	if err := pc.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readRTCP did not end on close")
	}
}

func requireKeyframeCalls(t *testing.T, calls <-chan struct{}, count int) {
	t.Helper()
	for range count {
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatal("keyframe handler was not called")
		}
	}
	if got := len(calls); got != 0 {
		t.Fatalf("len(calls) = %v, want %v", got, 0)
	}
}

// rtcpReads replays errs (nil = PLI packet), then closes drained and passes
// the reads to the connection
func rtcpReads(t *testing.T, errs ...error) (rtcpScript, *[]error, <-chan struct{}) {
	pli, err := rtcp.Marshal([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: 1}})
	if err != nil {
		t.Fatal(err)
	}

	drained := make(chan struct{})
	read := func(b []byte, a interceptor.Attributes, inner interceptor.RTCPReader) (int, interceptor.Attributes, error) {
		if len(errs) == 0 {
			select {
			case <-drained:
			default:
				close(drained)
			}
			return inner.Read(b, a)
		}
		err := errs[0]
		errs = errs[1:]
		if err != nil {
			return 0, nil, err
		}
		return copy(b, pli), a, nil
	}
	return read, &errs, drained
}

// TestReadRTCPSkipsBrokenPackets - failed reads must not end the loop,
// a later PLI still reaches the handler
func TestReadRTCPSkipsBrokenPackets(t *testing.T) {
	read, left, drained := rtcpReads(t, errors.New("broken packet"), io.ErrShortBuffer, nil)

	calls := make(chan struct{}, 1)
	sender, pc := newRTCPSender(t, newKeyframeTrack(func() { calls <- struct{}{} }), read)
	readUntilClose(t, sender, pc, drained)
	requireKeyframeCalls(t, calls, 1)
	if got := len(*left); got != 0 {
		t.Fatalf("len(*left) = %v, want %v", got, 0)
	}
}

// TestReadRTCPWithoutHandler - the NACK responder needs the reads, so the loop
// consumes packets until the connection is closed, also without a handler
func TestReadRTCPWithoutHandler(t *testing.T) {
	read, left, drained := rtcpReads(t, nil, nil, errors.New("broken packet"), nil)

	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "go2rtc")
	if err != nil {
		t.Fatal(err)
	}
	sender, pc := newRTCPSender(t, track, read)
	readUntilClose(t, sender, pc, drained)
	if got := len(*left); got != 0 {
		t.Fatalf("len(*left) = %v, want %v", got, 0)
	}
}

// newKeyframeTrack returns a track whose source calls handler on a keyframe request
func newKeyframeTrack(handler func()) *Track {
	camera := core.NewReceiver(nil, &core.Codec{})
	camera.OnKeyframe(handler)
	sender := core.NewSender(nil, &core.Codec{})
	sender.Bind(camera)

	track := NewTrack("video")
	track.setSender(sender)
	return track
}

// TestReadRTCPLateSender - a sender set after the loop started gets later PLI
// (ex. AddTrack of a backchannel after the connection)
func TestReadRTCPLateSender(t *testing.T) {
	pli, err := rtcp.Marshal([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: 1}})
	if err != nil {
		t.Fatal(err)
	}

	packets := make(chan []byte)
	drained := make(chan struct{})
	read := func(b []byte, a interceptor.Attributes, inner interceptor.RTCPReader) (int, interceptor.Attributes, error) {
		p, ok := <-packets
		if !ok {
			select {
			case <-drained:
			default:
				close(drained)
			}
			return inner.Read(b, a)
		}
		return copy(b, p), a, nil
	}

	track := NewTrack("video")
	sender, pc := newRTCPSender(t, track, rtcpScript(read))
	// the first PLI may still meet the new sender, so count instead of expecting one
	var calls atomic.Int32
	go func() {
		packets <- pli // the loop is running, no sender yet
		track.setSender(newKeyframeTrack(func() { calls.Add(1) }).sender)
		packets <- pli
		close(packets)
	}()
	readUntilClose(t, sender, pc, drained)

	{
		check := func() bool { return calls.Load() > 0 }
		deadline := time.Now().Add(5 * time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v; %v", 5*time.Second, "late sender got no keyframe request")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// TestReadRTCPStopsAfterTooManyErrors - a reader that only fails ends the loop
func TestReadRTCPStopsAfterTooManyErrors(t *testing.T) {
	var reads int
	read := func([]byte, interceptor.Attributes, interceptor.RTCPReader) (int, interceptor.Attributes, error) {
		reads++
		return 0, nil, errors.New("broken packet")
	}
	sender, _ := newRTCPSender(t, NewTrack("video"), rtcpScript(read))
	readRTCP(sender)
	if got := reads; got != maxRTCPReadErrors {
		t.Fatalf("reads = %v, want %v", got, maxRTCPReadErrors)
	}
}

// TestReadRTCPResetsErrorsAfterRead - only failed reads in a row end the loop,
// a good read in between starts the count again
func TestReadRTCPResetsErrorsAfterRead(t *testing.T) {
	var seq []error
	for range 2 {
		for range maxRTCPReadErrors - 1 {
			seq = append(seq, errors.New("broken packet"))
		}
		seq = append(seq, nil)
	}
	read, left, _ := rtcpReads(t, append(seq, io.EOF)...)

	calls := make(chan struct{}, 2)
	sender, _ := newRTCPSender(t, newKeyframeTrack(func() { calls <- struct{}{} }), read)
	readRTCP(sender)
	requireKeyframeCalls(t, calls, 2)
	if got := len(*left); got != 0 {
		t.Fatalf("len(*left) = %v, want %v", got, 0)
	}
}

// TestReadRTCPAfterNackLimiter - the limiter empties a NACK (foreign SSRC), a
// PLI in the same compound still reaches the keyframe reader
func TestReadRTCPAfterNackLimiter(t *testing.T) {
	compound, err := rtcp.Marshal([]rtcp.Packet{
		&rtcp.TransportLayerNack{SenderSSRC: 1, MediaSSRC: 0xdeadbeef, Nacks: []rtcp.NackPair{{PacketID: 7}}},
		&rtcp.PictureLossIndication{SenderSSRC: 1, MediaSSRC: 0x1234},
	})
	if err != nil {
		t.Fatal(err)
	}

	drained := make(chan struct{})
	var reads int
	read := func(b []byte, a interceptor.Attributes, inner interceptor.RTCPReader) (int, interceptor.Attributes, error) {
		if reads++; reads > 1 {
			if reads == 2 {
				close(drained)
			}
			return inner.Read(b, a)
		}
		return copy(b, compound), a, nil
	}

	calls := make(chan struct{}, 1)
	// the limiter wraps the script, like it wraps the connection in production
	limiter := newNackLimiter(nackMaxResendBytesPerSec, nackMaxResendsPerSeq)
	sender, pc := newRTCPSender(t, newKeyframeTrack(func() { calls <- struct{}{} }), rtcpScript(read), limiter)
	readUntilClose(t, sender, pc, drained)
	requireKeyframeCalls(t, calls, 1)
}
