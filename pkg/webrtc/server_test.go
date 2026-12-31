package webrtc

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestOfferWithoutMedia(t *testing.T) {
	const offer = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"

	for _, tt := range []struct {
		name string
		set  func(*Conn, string) error
	}{
		{"offer", (*Conn).SetOffer},
		{"reoffer", func(c *Conn, offer string) error {
			_, err := c.SetReOffer(offer)
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Conn{offer: "previous offer"}
			if err := tt.set(c, offer); !errors.Is(err, errNoMediaDescriptions) {
				t.Fatalf("expected no media descriptions error, got %v", err)
			}
			if c.offer != "previous offer" {
				t.Fatal("invalid offer changed connection state")
			}
		})
	}
}

// TestRenegotiationBackchannel - browser starts with recvonly audio and later
// enables two-way audio (recvonly => sendrecv) with renegotiation
func TestRenegotiationBackchannel(t *testing.T) {
	t.Parallel()

	api, err := NewAPI()
	if err != nil {
		t.Fatal(err)
	}

	// go2rtc side
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}

	conn := NewConn(pc)
	conn.Mode = core.ModePassiveConsumer
	defer conn.Close()

	// browser side
	browser, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()

	browserRecv := make(chan *rtp.Packet, 1)
	browser.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			received, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			select {
			case browserRecv <- received:
			default:
			}
		}
	})

	connected := make(chan struct{})
	browser.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			close(connected)
		}
	})

	// 1. Initial negotiation: browser only wants to receive audio
	_, err = browser.AddTransceiverFromKind(
		webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	)
	if err != nil {
		t.Fatal(err)
	}

	err = conn.SetOffer(createOffer(t, browser))
	if err != nil {
		t.Fatal(err)
	}

	// simulate streams.AddConsumer: camera audio => browser
	media := conn.getMedia("0", core.DirectionSendonly)
	if got := media; got == nil {
		t.Fatalf("media = %v, want non-nil", got)
	}
	codec := getCodec(media, core.CodecOpus)
	if got := codec; got == nil {
		t.Fatalf("codec = %v, want non-nil", got)
	}

	camera := core.NewReceiver(
		&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111},
	)
	err = conn.AddTrack(media, codec, camera)
	if err != nil {
		t.Fatal(err)
	}

	answer, err := conn.GetCompleteAnswer(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, part := answer, "a=sendonly"; !strings.Contains(got, part) {
		t.Fatalf("answer = %q, want to contain %q", got, part)
	}

	err = browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("connection timeout")
	}

	// 2. Renegotiation: browser enables microphone on the same transceiver
	mic, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "browser",
	)
	if err != nil {
		t.Fatal(err)
	}

	_, err = browser.AddTrack(mic)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(browser.GetTransceivers()); got != 1 {
		t.Fatalf("len(browser.GetTransceivers()) = %v, want %v", got, 1)
	} // same transceiver reused

	reoffer := createOffer(t, browser)
	if !(conn.IsReOffer(reoffer)) {
		t.Fatalf("conn.IsReOffer(reoffer) = false, want true")
	}

	medias, err := conn.SetReOffer(reoffer)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 1 {
		t.Fatalf("len(medias) = %v, want %v", got, 1)
	}
	if got := medias[0].Direction; got != core.DirectionRecvonly {
		t.Fatalf("medias[0].Direction = %q, want %q", got, core.DirectionRecvonly)
	}
	if got := medias[0].ID; got != "0" {
		t.Fatalf("medias[0].ID = %q, want %q", got, "0")
	}

	// simulate streams.AddConsumerMedias: browser audio => camera backchannel
	backCodec := getCodec(medias[0], core.CodecOpus)
	if got := backCodec; got == nil {
		t.Fatalf("backCodec = %v, want non-nil", got)
	}

	backchannel, err := conn.GetTrack(medias[0], backCodec)
	if err != nil {
		t.Fatal(err)
	}

	cameraRecv := make(chan struct{}, 1)
	sink := core.NewSender(medias[0], backCodec)
	sink.Handler = func(packet *rtp.Packet) {
		select {
		case cameraRecv <- struct{}{}:
		default:
		}
	}
	sink.WithParent(backchannel).Start()

	answer, err = conn.GetAnswer()
	if err != nil {
		t.Fatal(err)
	}
	if got, part := answer, "a=sendrecv"; !strings.Contains(got, part) {
		t.Fatalf("answer = %q, want to contain %q", got, part)
	}

	err = browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Check media flows in both directions on the same connection
	var gotCamera, gotBrowser bool
	timeout := time.After(10 * time.Second)

	for seq := uint16(0); !gotCamera || !gotBrowser; seq++ {
		select {
		case <-cameraRecv:
			gotCamera = true
		case received := <-browserRecv:
			if ext := received.GetExtension(4); len(ext) != 0 {
				t.Fatalf("received camera extension 4: %x", ext)
			}
			gotBrowser = true
		case <-timeout:
			t.Fatalf("media timeout: camera=%t browser=%t", gotCamera, gotBrowser)
		case <-time.After(20 * time.Millisecond):
		}

		packet := &rtp.Packet{
			Header: rtp.Header{
				Version: 2, PayloadType: 111, SequenceNumber: seq, Timestamp: uint32(seq) * 960, SSRC: 1234,
			},
			Payload: []byte{0xFC, 0xFF, 0xFE},
		}
		_ = mic.WriteRTP(packet)
		// The camera uses ID 4 for transport-wide CC, but the browser can use it for MID.
		source := &rtp.Packet{Header: packet.Header, Payload: packet.Payload}
		if err := source.SetExtension(4, []byte{1, 0}); err != nil {
			t.Fatal(err)
		}
		camera.WriteRTP(source)
	}

	// 4. New offer from another browser is not a renegotiation
	other, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	_, err = other.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio)
	if err != nil {
		t.Fatal(err)
	}
	if conn.IsReOffer(createOffer(t, other)) {
		t.Fatalf("conn.IsReOffer(createOffer(t, other)) = true, want false")
	}
}

func createOffer(t *testing.T, pc *webrtc.PeerConnection) string {
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}

	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	return pc.LocalDescription().SDP
}

func getCodec(media *core.Media, name string) *core.Codec {
	for _, codec := range media.Codecs {
		if strings.EqualFold(codec.Name, name) {
			return codec
		}
	}
	return nil
}

func TestAlexa(t *testing.T) {
	// from https://github.com/AlexxIT/go2rtc/issues/825
	offer := `v=0
o=- 3911343731 3911343731 IN IP4 0.0.0.0
s=a 2 z
c=IN IP4 0.0.0.0
t=0 0
a=group:BUNDLE audio0 video0
m=audio 1 UDP/TLS/RTP/SAVPF 96 0 8
a=candidate:1 1 UDP 2013266431 52.90.193.210 60128 typ host
a=candidate:2 1 TCP 1015021823 52.90.193.210 9 typ host tcptype active
a=candidate:3 1 TCP 1010827519 52.90.193.210 45962 typ host tcptype passive
a=candidate:1 2 UDP 2013266430 52.90.193.210 46109 typ host
a=candidate:2 2 TCP 1015021822 52.90.193.210 9 typ host tcptype active
a=candidate:3 2 TCP 1010827518 52.90.193.210 53795 typ host tcptype passive
a=setup:actpass
a=extmap:3 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time
a=rtpmap:96 opus/48000/2
a=rtpmap:0 PCMU/8000
a=rtpmap:8 PCMA/8000
a=rtcp:9 IN IP4 0.0.0.0
a=rtcp-mux
a=sendrecv
a=mid:audio0
a=ssrc:3573704076 cname:user3856789923@host-9dd1dd33
a=ice-ufrag:gxfV
a=ice-pwd:KepKrlQ1+LD+RGTAFaqVck
a=fingerprint:sha-256 A2:93:53:50:E4:2F:C5:4E:DF:7C:70:99:5A:A7:39:50:1A:63:E5:B2:CA:73:70:7A:C5:F4:01:BF:BD:99:57:FC
m=video 1 UDP/TLS/RTP/SAVPF 99
a=candidate:1 1 UDP 2013266431 52.90.193.210 60128 typ host
a=candidate:1 2 UDP 2013266430 52.90.193.210 46109 typ host
a=candidate:2 1 TCP 1015021823 52.90.193.210 9 typ host tcptype active
a=candidate:3 1 TCP 1010827519 52.90.193.210 45962 typ host tcptype passive
a=candidate:3 2 TCP 1010827518 52.90.193.210 53795 typ host tcptype passive
a=candidate:2 2 TCP 1015021822 52.90.193.210 9 typ host tcptype active
b=AS:2500
a=setup:actpass
a=extmap:3 http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time
a=rtpmap:99 H264/90000
a=rtcp:9 IN IP4 0.0.0.0
a=rtcp-mux
a=sendrecv
a=mid:video0
a=rtcp-fb:99 nack
a=rtcp-fb:99 nack pli
a=rtcp-fb:99 ccm fir
a=ssrc:3778078295 cname:user3856789923@host-9dd1dd33
a=ice-ufrag:gxfV
a=ice-pwd:KepKrlQ1+LD+RGTAFaqVck
a=fingerprint:sha-256 A2:93:53:50:E4:2F:C5:4E:DF:7C:70:99:5A:A7:39:50:1A:63:E5:B2:CA:73:70:7A:C5:F4:01:BF:BD:99:57:FC
`

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	conn := NewConn(pc)
	err = conn.SetOffer(offer)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.GetAnswer()
	if err != nil {
		t.Fatal(err)
	}
}
