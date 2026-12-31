package unifi

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

var streamsInit sync.Once

type micConsumer struct {
	core.Connection
	track *core.Receiver
}

func newMicConsumer(codecs ...*core.Codec) *micConsumer {
	if len(codecs) == 0 {
		codecs = []*core.Codec{{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}}
	}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: codecs}
	return &micConsumer{
		Connection: core.Connection{ID: core.NewID(), Medias: []*core.Media{media}},
	}
}

func (c *micConsumer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	c.track = core.NewReceiver(media, codec)
	return c.track, nil
}
func (c *micConsumer) AddTrack(*core.Media, *core.Codec, *core.Receiver) error { return nil }
func (c *micConsumer) Start() error                                            { return nil }

// When consumer B joins and leaves, the stream must keep the unifi producer alive for consumer A.
func TestStreamTwoConsumerLifecycle(t *testing.T) {
	streamsInit.Do(streams.Init)
	Init()

	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url": "rtp://" + udp.LocalAddr().String(), "codec": "opus", "samplingRate": 24000,
			})
			return
		}
		_, _ = w.Write([]byte(`{"featureFlags":{"hasSpeaker":true}}`))
	}))
	defer srv.Close()

	name := "unifi_two_consumers_" + strconv.Itoa(int(core.NewID()))
	stream, err := streams.New(name, "unifi://"+strings.TrimPrefix(srv.URL, "https://")+"/cam1?api_key=key1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	consA, consB := newMicConsumer(), newMicConsumer()
	if err := stream.AddConsumer(consA); err != nil {
		t.Fatal(err)
	}
	if err := stream.AddConsumer(consB); err != nil {
		t.Fatal(err)
	}

	stream.RemoveConsumer(consB)
	_ = consB.Stop()

	want := []byte{0xf8, 0x10, 0x20, 0x42}
	consA.track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, Timestamp: 960, SSRC: 1}, Payload: want})

	_ = udp.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, _, err := udp.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("consumer A audio must still reach camera after consumer B leaves: %v", err)
	}
	if !bytes.Equal(buf[12:n], want) {
		t.Fatalf("payload = %x, want %x", buf[12:n], want)
	}

	stream.RemoveConsumer(consA)
	_ = consA.Stop()
}

// Verify WebRTC -> G.722 -> AAC-LC ADTS end-to-end through streams negotiation.
func TestStreamWebRTCToAAC(t *testing.T) {
	streamsInit.Do(streams.Init)
	Init()

	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url": "udp://" + udp.LocalAddr().String(), "codec": "aac", "samplingRate": 22050,
			})
			return
		}
		_, _ = w.Write([]byte(`{"featureFlags":{"hasSpeaker":true}}`))
	}))
	defer srv.Close()

	name := "unifi_aac_" + strconv.Itoa(int(core.NewID()))
	stream, err := streams.New(name, "unifi://"+strings.TrimPrefix(srv.URL, "https://")+"/cam1?api_key=key1&audio=aac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	cons := newMicConsumer(
		&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2},
		&core.Codec{Name: core.CodecG722, ClockRate: 8000},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000},
		&core.Codec{Name: core.CodecPCMA, ClockRate: 8000},
	)
	if err := stream.AddConsumer(cons); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stream.RemoveConsumer(cons)
		_ = cons.Stop()
	}()

	if cons.track == nil || cons.track.Codec.Name != core.CodecG722 {
		t.Fatalf("negotiated codec = %v, want G722", cons.track)
	}

	g722Frame := make([]byte, 160) // 20 ms at 16 kHz
	go func() {
		for i := range 20 {
			cons.track.WriteRTP(&rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 9, Timestamp: uint32(i) * 160, SSRC: 1},
				Payload: g722Frame,
			})
			time.Sleep(5 * time.Millisecond)
		}
	}()

	_ = udp.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := udp.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("expected ADTS frame over UDP: %v", err)
	}
	if !aac.IsADTS(buf[:n]) {
		t.Fatalf("expected ADTS header, got %x", buf[:min(n, 16)])
	}
	if got := aac.ADTSToCodec(buf[:n]); got == nil || got.ClockRate != 22050 || got.Channels != 1 {
		t.Fatalf("ADTS codec = %v, want 22050/1", got)
	}
}
