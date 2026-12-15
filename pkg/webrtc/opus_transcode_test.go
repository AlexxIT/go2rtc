package webrtc

import (
	"bytes"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestOpusAudioTranscode(t *testing.T) {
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

	codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111}
	linear16 := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, PayloadType: core.PayloadTypeRAW}
	linear8 := &core.Codec{Name: core.CodecPCML, ClockRate: 8000, PayloadType: core.PayloadTypeRAW}
	media := &core.Media{ID: "0", Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{codec}, AllowTranscode: true}
	c.Medias = []*core.Media{media}
	payload := []byte{0xfc, 0xff, 0xfe}
	var track *core.Receiver
	var previous *core.Sender

	// Copy retains timing gaps; replacing a source starts at the end of
	// the last emitted packet, including when switching to native encoding.
	for i, tc := range []struct {
		src     *core.Codec
		payload []byte
		inputTS uint32
		wantTS  uint32
	}{
		{codec, payload, 90000, 90000},
		{codec, payload, 91920, 91920},
		{linear16, make([]byte, 640), 0, 92880},
		{linear8, make([]byte, 320), 0, 93840},
		{codec, payload, 123, 94800},
	} {
		if track == nil || track.Codec != tc.src {
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tc.src}}
			a, b := transcode.MatchMedia(src, media)
			if a != tc.src || b != codec {
				t.Fatalf("step %d: unexpected match %v, %v", i, a, b)
			}
			oldTrack := track
			track = core.NewReceiver(src, a)
			if err = c.AddTrack(media, b, track); err != nil {
				t.Fatal(err)
			}
			if len(c.Senders) != 1 || previous != nil && (previous.State() != "closed" || len(oldTrack.Senders()) != 0) {
				t.Fatal("old sender was not replaced")
			}
			previous = c.Senders[0]
		}

		track.Input(&rtp.Packet{Header: rtp.Header{Timestamp: tc.inputTS}, Payload: tc.payload})
		select {
		case p := <-wr.packets:
			if p.PayloadType != codec.PayloadType || p.Timestamp != tc.wantTS || p.SequenceNumber != uint16(i+1) || opus.PacketSamples(p.Payload) != 960 {
				t.Fatalf("step %d: unexpected RTP: PT=%d TS=%d seq=%d len=%d", i, p.PayloadType, p.Timestamp, p.SequenceNumber, len(p.Payload))
			}
			if tc.src == codec {
				if !bytes.Equal(p.Payload, tc.payload) {
					t.Fatal("Opus passthrough changed data")
				}
			} else {
				decoder, err := opus.NewDecoder(48000, 2)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := decoder.Decode(make([]int16, 1920), p.Payload); err != nil || n != 1920 {
					t.Fatalf("invalid encoded packet: %d, %v", n, err)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("step %d: no audio packet", i)
		}
	}
}
