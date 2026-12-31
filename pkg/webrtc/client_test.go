package webrtc

import (
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestOfferAnswer(t *testing.T) {
	api, err := NewAPI()
	if err != nil {
		t.Fatal(err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	prod := NewConn(pc)

	medias := []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
		{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		{Kind: core.KindAudio, Direction: core.DirectionSendonly},
	}

	offer, err := prod.CreateOffer(medias)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(offer); got == 0 {
		t.Errorf("len(offer) = %v, want nonzero, not %v", got, 0)
	}

	if got := len(prod.pc.GetReceivers()); got != 2 {
		t.Fatalf("len(prod.pc.GetReceivers()) = %v, want %v", got, 2)
	}
	if got := len(prod.pc.GetSenders()); got != 1 {
		t.Fatalf("len(prod.pc.GetSenders()) = %v, want %v", got, 1)
	}

	answer := `v=0
o=- 1934370540648269799 1678277622 IN IP4 0.0.0.0
s=-
t=0 0
a=fingerprint:sha-256 77:8C:9A:62:51:81:69:EA:4E:BE:93:6B:4E:DF:51:D2:2F:E3:DF:E7:F4:8A:18:1A:C0:74:FA:AE:B8:98:29:9B
a=extmap-allow-mixed
a=group:BUNDLE 0 1 2
m=video 9 UDP/TLS/RTP/SAVPF 97
c=IN IP4 0.0.0.0
a=setup:active
a=mid:0
a=ice-ufrag:xxx
a=ice-pwd:xxx
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:97 H264/90000
a=fmtp:97 packetization-mode=1;profile-level-id=42e01f
a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=ssrc:2815449682 cname:go2rtc
a=ssrc:2815449682 msid:go2rtc video
a=ssrc:2815449682 mslabel:go2rtc
a=ssrc:2815449682 label:video
a=msid:go2rtc video
a=sendonly
m=audio 9 UDP/TLS/RTP/SAVPF 8
c=IN IP4 0.0.0.0
a=setup:active
a=mid:1
a=ice-ufrag:xxx
a=ice-pwd:xxx
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:8 PCMA/8000
a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=ssrc:1392166302 cname:go2rtc
a=ssrc:1392166302 msid:go2rtc audio
a=ssrc:1392166302 mslabel:go2rtc
a=ssrc:1392166302 label:audio
a=msid:go2rtc audio
a=sendonly
m=audio 9 UDP/TLS/RTP/SAVPF 0
c=IN IP4 0.0.0.0
a=setup:active
a=mid:2
a=ice-ufrag:xxx
a=ice-pwd:xxx
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:0 PCMU/8000
a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=recvonly
`

	err = prod.SetAnswer(answer)
	if err != nil {
		t.Fatal(err)
	}

	sender := prod.pc.GetSenders()[0]

	caps := webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypePCMU,
		ClockRate: 8000,
		Channels:  0,
	}
	track := sender.Track()
	track, err = webrtc.NewTrackLocalStaticRTP(caps, track.ID(), track.StreamID())
	if err != nil {
		t.Fatal(err)
	}

	err = sender.ReplaceTrack(track)
	if err != nil {
		t.Fatal(err)
	}
}

// OnTrack can run before SetAnswer returns, so it must find c.Medias already set.
// Fails with -race when c.Medias is set after SetRemoteDescription.
func TestClientTrackBeforeSetAnswerReturns(t *testing.T) {
	api, err := NewAPI()
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	prod := NewConn(pc)
	prod.Mode = core.ModeActiveProducer
	t.Cleanup(func() { _ = prod.Close() })

	offer, err := prod.CreateCompleteOffer([]*core.Media{{Kind: core.KindVideo, Direction: core.DirectionRecvonly}})
	if err != nil {
		t.Fatal(err)
	}

	camera, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = camera.Close() })

	video, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "camera")
	if err != nil {
		t.Fatal(err)
	}
	_, err = camera.AddTrack(video)
	if err != nil {
		t.Fatal(err)
	}

	if err := camera.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		t.Fatal(err)
	}
	answer, err := camera.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(camera)
	if err := camera.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	// the camera sends independently of SetAnswer, like a real one
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for seq := uint16(0); ; seq++ {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq}, Payload: []byte{0x41}}
			_ = video.WriteRTP(pkt)
		}
	}()

	if err := prod.SetAnswer(camera.LocalDescription().SDP); err != nil {
		t.Fatal(err)
	}

	media := prod.GetMedias()[0]
	codec := media.Codecs[0]
	track, err := prod.GetTrack(media, codec)
	if err != nil {
		t.Fatal(err)
	}

	received := make(chan struct{})
	var once sync.Once
	sink := core.NewSender(media, codec)
	sink.Handler = func(*rtp.Packet) { once.Do(func() { close(received) }) }
	sink.WithParent(track).Start()
	t.Cleanup(sink.Close)

	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("no video from the remote track")
	}
}
