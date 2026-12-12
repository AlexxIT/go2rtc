package wyoming

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

func TestMicConsumerAudio(t *testing.T) {
	for _, tt := range []struct {
		name          string
		codec         *core.Codec
		payload, want []byte
	}{
		{"copy", &core.Codec{Name: core.CodecPCML, ClockRate: 16000}, bytes.Repeat([]byte{1, 2}, 320), bytes.Repeat([]byte{1, 2}, 320)},
		{"convert", &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, bytes.Repeat([]byte{0xff}, 160), make([]byte, 640)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			chunks := make(chan []byte, 1)
			c := newMicConsumer(func(chunk []byte) { chunks <- bytes.Clone(chunk) })
			media := c.Medias[0]
			src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{tt.codec}}
			input, dst := transcode.MatchMedia(src, media)
			if input != tt.codec || dst == nil || dst.Name != core.CodecPCML || dst.ClockRate != 16000 || dst.Channels != 1 {
				t.Fatalf("unexpected match: %v, %v", input, dst)
			}
			track := core.NewReceiver(src, input)
			if err := c.AddTrack(media, dst, track); err != nil {
				t.Fatal(err)
			}
			defer c.Senders[0].Wait()
			defer c.Stop()
			if c.Senders[0].Codec != dst {
				t.Fatal("sender must describe the output format")
			}
			track.WriteRTP(&core.Packet{Payload: tt.payload})
			select {
			case chunk := <-chunks:
				if !bytes.Equal(chunk, tt.want) {
					t.Fatalf("unexpected audio chunk: %d bytes", len(chunk))
				}
			case <-time.After(5 * time.Second):
				t.Fatal("audio chunk timeout")
			}
		})
	}
}

func TestBackchannelAudioTranscode(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	defer conn.Close()
	if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	b := newBackchannel(conn)
	media := b.Medias[0]
	src := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{
		{Name: core.CodecPCML, ClockRate: 44100},
	}}
	input, dst := transcode.MatchMedia(src, media)
	if input == nil || dst == nil || dst.ClockRate != 22050 || dst.Channels != 1 {
		t.Fatalf("unexpected match: %v, %v", input, dst)
	}
	track := core.NewReceiver(src, input)
	if err := b.AddTrack(media, dst, track); err != nil {
		t.Fatal(err)
	}
	defer b.Senders[0].Wait()
	defer b.Stop()

	// 20 ms at 44.1 kHz becomes 20 ms at 22.05 kHz (441 samples).
	track.WriteRTP(&core.Packet{Payload: make([]byte, 1764)})
	event, err := NewAPI(peer).ReadEvent()
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != "audio-chunk" || !strings.Contains(event.Data, `"rate":22050,"width":2,"channels":1`) ||
		!bytes.Equal(event.Payload, make([]byte, 882)) {
		t.Fatalf("unexpected event: %s %s, %d bytes", event.Type, event.Data, len(event.Payload))
	}
}
