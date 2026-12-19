package webrtc

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
)

// playoutDelayPeers connects a go2rtc server connection, with MaxPlayoutDelay
// set to maxDelay, to a plain pion receiver. negotiate says whether the
// receiver offers the playout delay extension, as Chrome does. It returns the
// server track, its payload type, a channel of the packets the receiver gets
// and the header extension ids the server negotiated.
func playoutDelayPeers(t *testing.T, maxDelay *time.Duration, negotiate bool) (*Track, uint8, <-chan *rtp.Packet, map[string]int) {
	t.Helper()

	MaxPlayoutDelay = maxDelay
	t.Cleanup(func() { MaxPlayoutDelay = nil })

	api, err := NewServerAPI("", "", &Filters{Loopback: true, Networks: []string{"udp4"}})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	conn := NewConn(pc)
	t.Cleanup(func() { _ = conn.Close() })

	m := &pion.MediaEngine{}
	if err = m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if negotiate {
		ext := pion.RTPHeaderExtensionCapability{URI: PlayoutDelayURI}
		if err = m.RegisterHeaderExtension(ext, pion.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
	}
	settings := pion.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	remote, err := pion.NewAPI(pion.WithMediaEngine(m), pion.WithSettingEngine(settings)).NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })

	if _, err = remote.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{
		Direction: pion.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatal(err)
	}

	packets := make(chan *rtp.Packet, 100)
	remote.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		for {
			packet, _, readErr := track.ReadRTP()
			if readErr != nil {
				return
			}
			select {
			case packets <- packet:
			default:
			}
		}
	})

	// The browser makes the offer, as in the go2rtc WebRTC API.
	offer, err := remote.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := pion.GatheringCompletePromise(remote)
	if err = remote.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	if err = pc.SetRemoteDescription(*remote.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	track := NewTrack("video")
	if _, err = pc.AddTrack(track); err != nil {
		t.Fatal(err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered = pion.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	if err = remote.SetRemoteDescription(*pc.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for pc.ConnectionState() != pion.PeerConnectionStateConnected {
		if time.Now().After(deadline) {
			t.Fatal("not connected")
		}
		time.Sleep(10 * time.Millisecond)
	}

	ids := map[string]int{}
	var pt uint8
	for _, tr := range pc.GetTransceivers() {
		if codecs := tr.Sender().GetParameters().Codecs; len(codecs) > 0 {
			pt = uint8(codecs[0].PayloadType)
		}
		for _, ext := range tr.Sender().GetParameters().HeaderExtensions {
			ids[ext.URI] = ext.ID
		}
	}
	return track, pt, packets, ids
}

func firstPacket(t *testing.T, track *Track, pt uint8, packets <-chan *rtp.Packet) *rtp.Packet {
	t.Helper()
	for i := 0; i < 50; i++ {
		_ = track.WriteRTP(pt, &rtp.Packet{
			Header:  rtp.Header{Version: 2, Timestamp: uint32(i) * 3000},
			Payload: []byte{0x65, 1, 2, 3},
		})
		select {
		case packet := <-packets:
			return packet
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatal("no packet received")
	return nil
}

func durationPtr(d time.Duration) *time.Duration { return &d }

func TestPlayoutDelayIsSentWhenEnabledAndNegotiated(t *testing.T) {
	for _, tc := range []struct {
		max  time.Duration
		want rtp.PlayoutDelayExtension
	}{
		{0, rtp.PlayoutDelayExtension{MinDelay: 0, MaxDelay: 0}},
		{100 * time.Millisecond, rtp.PlayoutDelayExtension{MinDelay: 0, MaxDelay: 10}},
	} {
		t.Run(tc.max.String(), func(t *testing.T) {
			track, pt, packets, ids := playoutDelayPeers(t, durationPtr(tc.max), true)

			id, ok := ids[PlayoutDelayURI]
			if !ok {
				t.Fatalf("extension not negotiated: %v", ids)
			}

			packet := firstPacket(t, track, pt, packets)
			payload := packet.GetExtension(uint8(id))
			if payload == nil {
				t.Fatalf("packet has no playout delay extension: %v", packet.Header)
			}
			var got rtp.PlayoutDelayExtension
			if err := got.Unmarshal(payload); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("playout delay = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPlayoutDelayIsNotSent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		max       *time.Duration
		negotiate bool
	}{
		{"disabled", nil, true},
		{"not offered by the receiver", durationPtr(0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			track, pt, packets, ids := playoutDelayPeers(t, tc.max, tc.negotiate)

			if _, ok := ids[PlayoutDelayURI]; ok {
				t.Fatalf("extension negotiated: %v", ids)
			}

			packet := firstPacket(t, track, pt, packets)
			for _, id := range packet.GetExtensionIDs() {
				if payload := packet.GetExtension(id); len(payload) == 3 {
					t.Fatalf("unexpected 3-byte extension %d: %v", id, payload)
				}
			}
		})
	}
}

func TestPlayoutDelayOutOfRange(t *testing.T) {
	MaxPlayoutDelay = durationPtr(time.Minute)
	t.Cleanup(func() { MaxPlayoutDelay = nil })

	if _, err := NewServerAPI("", "", nil); err == nil {
		t.Fatal("NewServerAPI accepted a playout delay above 40.95 s")
	}
}
