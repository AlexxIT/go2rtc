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
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

var streamsInit sync.Once

func TestAPIStreamsMasksAPIKey(t *testing.T) {
	streamsInit.Do(streams.Init)

	apiKey := "api-streams-key-" + strconv.Itoa(int(core.NewID()))
	name := "doorbell_" + apiKey

	streams.HandleFunc("unifi", func(string) (core.Producer, error) { return nil, nil })
	if _, err := streams.New(name, "unifi://192.168.1.1/camera1?api_key="+apiKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })

	Init()

	for _, path := range []string{"/api/streams", "/api/streams?src=" + name} {
		w := httptest.NewRecorder()
		http.DefaultServeMux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, w.Code)
		}
		if body := w.Body.String(); !strings.Contains(body, "api_key=***") || strings.Contains(body, apiKey) {
			t.Fatalf("%s: api_key not masked in %s", path, body)
		}
	}
}

type micConsumer struct {
	core.Connection
	track *core.Receiver
}

func newMicConsumer() *micConsumer {
	codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
	return &micConsumer{
		Connection: core.Connection{ID: core.NewID(), Medias: []*core.Media{media}},
		track:      core.NewReceiver(media, codec),
	}
}

func (c *micConsumer) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) { return c.track, nil }
func (c *micConsumer) AddTrack(*core.Media, *core.Codec, *core.Receiver) error   { return nil }
func (c *micConsumer) Start() error                                              { return nil }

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
