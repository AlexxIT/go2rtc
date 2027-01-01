package webrtc

import (
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/stretchr/testify/require"
)

type countingRTCPWriter struct {
	mu   sync.Mutex
	pkts []rtcp.Packet
}

func (w *countingRTCPWriter) WriteRTCP(pkts []rtcp.Packet) error {
	w.mu.Lock()
	w.pkts = append(w.pkts, pkts...)
	w.mu.Unlock()
	return nil
}

func (w *countingRTCPWriter) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pkts)
}

// TestPLIRequesterRateLimit - many keyframe requests at once send one PLI for
// the remote SSRC, the next request after pliMinInterval sends another one
func TestPLIRequesterRateLimit(t *testing.T) {
	w := &countingRTCPWriter{}
	request := newPLIRequester(w, 1234)

	for range 10 {
		request()
	}
	require.Eventually(t, func() bool { return w.count() == 1 }, time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, 1, w.count(), "burst of requests must send a single PLI")

	pli, ok := w.pkts[0].(*rtcp.PictureLossIndication)
	require.True(t, ok)
	require.Equal(t, uint32(1234), pli.MediaSSRC)

	time.Sleep(pliMinInterval)
	request()
	require.Eventually(t, func() bool { return w.count() == 2 }, time.Second, 5*time.Millisecond)
}

// TestActiveProducerKeyframeRequest - go2rtc dials a camera (like Nest) and
// receives its video; a keyframe request from a consumer reaches the camera as PLI
func TestActiveProducerKeyframeRequest(t *testing.T) {
	// no periodic PLI, so only the on-demand request can reach the camera
	pli, _ := connectActiveProducer(t, -1)
	receiver := lastReceiver

	// drain anything sent while connecting (Pion may send its own PLI on start)
	time.Sleep(pliMinInterval)
	for len(pli) > 0 {
		<-pli
	}

	// a new consumer joins the running stream and asks for a keyframe
	receiver.RequestKeyframe()

	select {
	case ssrc := <-pli:
		require.NotZero(t, ssrc)
	case <-time.After(5 * time.Second):
		t.Fatal("camera was not asked for a keyframe")
	}
}

// TestActiveProducerPeriodicKeyframe - without any consumer requests the camera
// is asked for a keyframe every KeyframeInterval
func TestActiveProducerPeriodicKeyframe(t *testing.T) {
	const interval = 300 * time.Millisecond
	pli, closeConn := connectActiveProducer(t, interval)

	got := 0
	deadline := time.After(2 * time.Second)
	for got < 3 {
		select {
		case <-pli:
			got++
		case <-deadline:
			t.Fatalf("expected periodic PLI, got %d", got)
		}
	}

	// after the connection closes the periodic requests stop
	closeConn()
	time.Sleep(interval)
	for len(pli) > 0 {
		<-pli
	}
	time.Sleep(2 * interval)
	require.Empty(t, pli, "PLI sent after the connection was closed")
}

var lastReceiver *core.Receiver

// connectActiveProducer connects go2rtc as an active producer to a Pion
// "camera" that sends H264, returns the PLI SSRCs the camera receives and a
// function that closes the go2rtc side
func connectActiveProducer(t *testing.T, keyframeInterval time.Duration) (chan uint32, func()) {
	t.Helper()
	api, err := NewAPI()
	require.Nil(t, err)

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	require.Nil(t, err)

	conn := NewConn(pc)
	conn.Mode = core.ModeActiveProducer
	conn.KeyframeInterval = keyframeInterval
	t.Cleanup(func() { _ = conn.Close() })

	// the camera, a plain Pion peer that sends H264
	cameraEngine := &webrtc.MediaEngine{}
	require.Nil(t, cameraEngine.RegisterDefaultCodecs())
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	camera, err := webrtc.NewAPI(webrtc.WithMediaEngine(cameraEngine), webrtc.WithSettingEngine(settings)).
		NewPeerConnection(webrtc.Configuration{})
	require.Nil(t, err)
	t.Cleanup(func() { _ = camera.Close() })

	video, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"},
		"video", "camera",
	)
	require.Nil(t, err)
	sender, err := camera.AddTrack(video)
	require.Nil(t, err)

	pli := make(chan uint32, 100)
	go func() {
		for {
			pkts, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				if v, ok := p.(*rtcp.PictureLossIndication); ok {
					pli <- v.MediaSSRC
				}
			}
		}
	}()

	offer, err := conn.CreateCompleteOffer([]*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
	})
	require.Nil(t, err)
	require.Nil(t, camera.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}))
	answer, err := camera.CreateAnswer(nil)
	require.Nil(t, err)
	gathered := webrtc.GatheringCompletePromise(camera)
	require.Nil(t, camera.SetLocalDescription(answer))
	<-gathered
	require.Nil(t, conn.SetAnswer(camera.LocalDescription().SDP))

	// send frames until go2rtc has the receiver for the camera track (OnTrack)
	var receiver *core.Receiver
	frame := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00}
	require.Eventually(t, func() bool {
		_ = video.WriteSample(media.Sample{Data: frame, Duration: 40 * time.Millisecond})
		conn.receiverMu.Lock()
		defer conn.receiverMu.Unlock()
		if len(conn.Receivers) > 0 {
			receiver = conn.Receivers[0]
		}
		return receiver != nil
	}, 10*time.Second, 40*time.Millisecond)

	lastReceiver = receiver
	return pli, func() { _ = conn.Close() }
}
