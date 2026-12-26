package webrtc

import (
	"bytes"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// Check the actual RTP emitted by the local track without an ICE connection.
func TestAudioTranscode(t *testing.T) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	c := &Conn{pc: pc, Mode: core.ModeActiveProducer}
	defer func() {
		for _, sender := range c.Senders {
			sender.Close()
			sender.Wait()
		}
	}()

	local := NewTrack(core.KindAudio)
	wr := &audioPacketWriter{packets: make(chan *rtp.Packet, 4)}
	local.writer = wr
	tr, err := pc.AddTransceiverFromTrack(local, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		t.Fatal(err)
	}
	if err = tr.SetMid("0"); err != nil {
		t.Fatal(err)
	}

	medias := UnmarshalMedias([]*sdp.MediaDescription{{
		MediaName: sdp.MediaName{Media: "audio", Formats: []string{"8", "0"}},
		Attributes: []sdp.Attribute{
			{Key: "sendrecv"},
			{Key: "mid", Value: "0"},
			{Key: "rtpmap", Value: "8 PCMA/8000"},
			{Key: "rtpmap", Value: "0 PCMU/8000"},
		},
	}})
	if len(medias) != 2 || medias[0].AllowTranscode || !medias[1].AllowTranscode || len(medias[1].Codecs) != 2 {
		t.Fatal("unexpected WebRTC media capabilities")
	}
	media := medias[1]
	c.Medias = medias

	// Both direct copy and conversion use the advertised G.711 codecs.
	// A second source with the same destination must not reuse the old
	// converter. Switching the G.711 payload type must not reset the clock.
	var previous *core.Sender
	var previousTrack *core.Receiver
	for i, tt := range []struct {
		src     *core.Codec
		payload []byte
		pt      byte
		want    byte
	}{
		{&core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, bytes.Repeat([]byte{0xd5}, 1024), 8, 0xd5},
		{&core.Codec{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW}, make([]byte, 4096), 8, 0xd5},
		{&core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, bytes.Repeat([]byte{0xff}, 1024), 0, 0xff},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
		input, dst := transcode.MatchMedia(src, media)
		if input != tt.src || dst == nil || dst.PayloadType != tt.pt || dst.ClockRate != 8000 {
			t.Fatalf("step %d: unexpected match %v, %v", i, input, dst)
		}
		track := core.NewReceiver(src, input)
		if err := c.AddTrack(media, dst, track); err != nil {
			t.Fatal(err)
		}
		if len(c.Senders) != 1 || c.Senders[0].Codec != dst {
			t.Fatal("sender must use the negotiated codec")
		}
		if previous != nil && (previous.State() != "closed" || len(previousTrack.Senders()) != 0) {
			t.Fatal("old input was not detached")
		}
		previous, previousTrack = c.Senders[0], track

		track.Input(&rtp.Packet{Payload: tt.payload})
		select {
		case packet := <-wr.packets:
			if packet.PayloadType != tt.pt || packet.Timestamp != uint32(i)*1024 || packet.SequenceNumber != uint16(i+1) ||
				!bytes.Equal(packet.Payload, bytes.Repeat([]byte{tt.want}, 1024)) {
				t.Fatalf("step %d: unexpected RTP: PT=%d TS=%d seq=%d len=%d", i, packet.PayloadType, packet.Timestamp, packet.SequenceNumber, len(packet.Payload))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("step %d: no audio packet", i)
		}
	}
}

// A connected passive consumer must start a replacement sender immediately,
// without another offer/answer exchange. Offer only PCMU to exercise the
// conversion path when PCMA is not available.
func TestAudioTranscodePassiveConsumer(t *testing.T) {
	api, err := NewServerAPI("", "", &Filters{Loopback: true, Networks: []string{"udp4"}})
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

	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		PayloadType:        0,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	browser, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	defer func() {
		for _, sender := range conn.Senders {
			sender.Close()
			sender.Wait()
		}
	}()

	packets := make(chan *rtp.Packet, 4)
	done := make(chan struct{})
	defer close(done)
	browser.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			packet, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			select {
			case packets <- packet:
			case <-done:
				return
			}
		}
	})
	_, err = browser.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetOffer(createOffer(t, browser)); err != nil {
		t.Fatal(err)
	}
	media := conn.getMedia("0", core.DirectionSendonly)
	if media == nil || !media.AllowTranscode || len(media.Codecs) != 1 || media.Codecs[0].Name != core.CodecPCMU {
		t.Fatalf("expected a PCMU-only outgoing media, got %v", media)
	}
	codec := media.Codecs[0]

	var previous *core.Sender
	var previousTrack *core.Receiver
	for i, tt := range []struct {
		src     *core.Codec
		payload []byte
		want    byte
	}{
		// Negative zero must be copied verbatim, not decoded and encoded again.
		{&core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, bytes.Repeat([]byte{0x7f}, 1024), 0x7f},
		// 2048 little-endian samples of value 1024 become 1024 mu-law samples.
		{&core.Codec{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW}, bytes.Repeat([]byte{0, 4}, 2048), 0xcd},
		// PCMA is not offered, so A-law input must also be converted to mu-law.
		{&core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, bytes.Repeat([]byte{0xd5}, 1024), 0xfe},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
		input, dst := transcode.MatchMedia(src, media)
		if input != tt.src || dst != codec || dst.ClockRate != 8000 || dst.PayloadType != 0 {
			t.Fatalf("step %d: unexpected match %v, %v", i, input, dst)
		}
		track := core.NewReceiver(src, input)
		if err := conn.AddTrack(media, dst, track); err != nil {
			t.Fatal(err)
		}
		if len(conn.Senders) != 1 || conn.Senders[0].Codec != codec {
			t.Fatal("expected exactly one sender using the negotiated codec")
		}
		sender := conn.Senders[0]
		if i == 0 {
			// Negotiate once. Later replacements must work on this connection.
			answer, err := conn.GetCompleteAnswer(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
				t.Fatal(err)
			}
			// State also confirms that the connection callback started the
			// initial sender before we change the sender list.
			deadline := time.Now().Add(10 * time.Second)
			for sender.State() != "connected" || browser.ConnectionState() != webrtc.PeerConnectionStateConnected {
				if time.Now().After(deadline) {
					t.Fatal("connection timeout")
				}
				time.Sleep(10 * time.Millisecond)
			}
		} else if previous.State() != "closed" || len(previousTrack.Senders()) != 0 || sender.State() != "connected" {
			t.Fatal("replacement sender was not started or previous input was not detached")
		}
		previous, previousTrack = sender, track

		track.WriteRTP(&core.Packet{Payload: tt.payload})
		select {
		case packet := <-packets:
			if packet.PayloadType != 0 || packet.Timestamp != uint32(i)*1024 || packet.SequenceNumber != uint16(i+1) ||
				!bytes.Equal(packet.Payload, bytes.Repeat([]byte{tt.want}, 1024)) {
				t.Fatalf("step %d: unexpected RTP: PT=%d TS=%d seq=%d len=%d", i, packet.PayloadType, packet.Timestamp, packet.SequenceNumber, len(packet.Payload))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("step %d: no audio packet", i)
		}
	}
	if pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		t.Fatal("connection did not survive sender replacement")
	}
}

type audioPacketWriter struct{ packets chan *rtp.Packet }

func (w *audioPacketWriter) WriteRTP(header *rtp.Header, payload []byte) (int, error) {
	w.packets <- &rtp.Packet{Header: *header, Payload: bytes.Clone(payload)}
	return len(payload), nil
}

func (*audioPacketWriter) Write(b []byte) (int, error) { return len(b), nil }

func TestG722AudioTranscode(t *testing.T) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	c := &Conn{pc: pc, Mode: core.ModeActiveProducer}
	defer func() {
		for _, sender := range c.Senders {
			sender.Close()
			sender.Wait()
		}
	}()
	local := NewTrack(core.KindAudio)
	wr := &audioPacketWriter{packets: make(chan *rtp.Packet, 4)}
	local.writer = wr
	tr, err := pc.AddTransceiverFromTrack(local, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		t.Fatal(err)
	}
	if err = tr.SetMid("0"); err != nil {
		t.Fatal(err)
	}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000, PayloadType: 9}
	narrow := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW}
	media := &core.Media{ID: "0", Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{narrow, wide}, AllowTranscode: true}
	c.Medias = []*core.Media{media}
	var enc g722.Encoder
	want := make([]byte, 160)
	enc.Encode(want, make([]int16, 320))
	var ts uint32
	var previous *core.Sender
	for i, tt := range []struct {
		src, dst      *core.Codec
		payload, want []byte
	}{
		{linear, wide, make([]byte, 640), want},
		{wide, wide, bytes.Repeat([]byte{0x55}, 160), bytes.Repeat([]byte{0x55}, 160)},
		{narrow, narrow, bytes.Repeat([]byte{0xff}, 1024), bytes.Repeat([]byte{0xff}, 1024)},
		{linear, wide, make([]byte, 640), want},
	} {
		src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.src}}
		a, b := transcode.MatchMedia(src, media)
		if a != tt.src || b != tt.dst {
			t.Fatalf("step %d: unexpected match %v, %v", i, a, b)
		}
		track := core.NewReceiver(src, a)
		if err := c.AddTrack(media, b, track); err != nil {
			t.Fatal(err)
		}
		if len(c.Senders) != 1 || c.Senders[0].Codec != b || previous != nil && previous.State() != "closed" {
			t.Fatal("old sender was not replaced")
		}
		previous = c.Senders[0]
		track.Input(&rtp.Packet{Payload: tt.payload})
		select {
		case p := <-wr.packets:
			if p.PayloadType != b.PayloadType || p.Timestamp != ts || p.SequenceNumber != uint16(i+1) || !bytes.Equal(p.Payload, tt.want) {
				t.Fatalf("step %d: PT=%d TS=%d seq=%d len=%d", i, p.PayloadType, p.Timestamp, p.SequenceNumber, len(p.Payload))
			}
			ts += uint32(len(p.Payload))
		case <-time.After(5 * time.Second):
			t.Fatalf("step %d: no audio packet", i)
		}
	}
}
