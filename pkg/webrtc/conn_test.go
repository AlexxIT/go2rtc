package webrtc

import (
	"bytes"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
)

func TestUnmatchedRemoteTrack(t *testing.T) {
	pc, err := pion.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	for _, mode := range []core.Mode{core.ModePassiveConsumer, core.ModePassiveProducer, core.ModeActiveProducer} {
		c := &Conn{pc: pc, Mode: mode}
		if media, codec := c.getMediaCodec(nil); media != nil || codec != nil {
			t.Fatalf("mode %v: unexpected match", mode)
		}
	}
}

// Exercise the actual connection lifecycle and Pion NACK responder over local ICE.
// The test receiver accepts a duplicate only so we can verify a requested repair
// without relying on random packet loss. Production replay protection is unchanged.
func TestConnectionRetransmitsNack(t *testing.T) {
	t.Parallel()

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

	settings := pion.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	settings.DisableSRTPReplayProtection(true)
	remoteAPI := pion.NewAPI(pion.WithSettingEngine(settings))
	remote, err := remoteAPI.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })

	packets := make(chan *rtp.Packet, 8)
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
	track := NewTrack("video")
	_, err = pc.AddTrack(track)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pc.CreateDataChannel("test", nil)
	if err != nil {
		t.Fatal(err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := pion.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("offer ICE timeout")
	}
	if err := remote.SetRemoteDescription(*pc.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := remote.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered = pion.GatheringCompletePromise(remote)
	if err := remote.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("answer ICE timeout")
	}
	if err := pc.SetRemoteDescription(*remote.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	{
		check := func() bool { return pc.ConnectionState() == pion.PeerConnectionStateConnected }
		deadline := time.Now().Add(5 * time.Second)
		for !check() {
			if !time.Now().Before(deadline) {
				t.Fatalf("condition not met within %v", 5*time.Second)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	if err := track.WriteRTP(96, &rtp.Packet{
		Header: rtp.Header{Version: 2, Marker: true, Timestamp: 90000}, Payload: []byte{0x65, 0x88, 0x84},
	}); err != nil {
		t.Fatal(err)
	}
	var original *rtp.Packet
	select {
	case original = <-packets:
	case <-time.After(2 * time.Second):
		t.Fatal("initial RTP missing")
	}
	if err := remote.WriteRTCP([]rtcp.Packet{&rtcp.TransportLayerNack{
		SenderSSRC: 1, MediaSSRC: original.SSRC,
		Nacks: []rtcp.NackPair{{PacketID: original.SequenceNumber}},
	}}); err != nil {
		t.Fatal(err)
	}
	select {
	case repaired := <-packets:
		if want, got := original.SequenceNumber, repaired.SequenceNumber; got != want {
			t.Fatalf("repaired.SequenceNumber = %v, want %v", got, want)
		}
		if want, got := original.Timestamp, repaired.Timestamp; got != want {
			t.Fatalf("repaired.Timestamp = %v, want %v", got, want)
		}
		if want, got := original.Payload, repaired.Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
			t.Fatalf("repaired.Payload = %x, want %x", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("go2rtc did not retransmit the packet requested by NACK")
	}
}
