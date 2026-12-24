package webrtc

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api/ws"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	pion "github.com/pion/webrtc/v4"
)

// testCamera is a producer with H264 video, so an offer has something to match.
type testCamera struct {
	core.Connection
}

func (c *testCamera) Start() error {
	return nil
}

func TestFailedOfferClosesConnection(t *testing.T) {
	offers := map[string]string{
		// fails in SetOffer
		"invalid SDP": "invalid",
		// fails in SetRemoteDescription, after the stream already has the connection
		"no ICE credentials": "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\n" +
			"m=video 9 UDP/TLS/RTP/SAVPF 96\r\nc=IN IP4 0.0.0.0\r\n" +
			"a=mid:0\r\na=rtpmap:96 H264/90000\r\na=recvonly\r\n",
	}

	handlers := map[string]func(stream *streams.Stream, name, offer string) error{
		"HTTP consumer": func(stream *streams.Stream, _, offer string) error {
			_, err := ExchangeSDP(stream, offer, "", "")
			return err
		},
		"HTTP producer": func(_ *streams.Stream, name, offer string) error {
			w := httptest.NewRecorder()
			inputWebRTC(w, httptest.NewRequest("POST", "/api/webrtc?dst="+name, strings.NewReader(offer)))
			if w.Code >= 400 {
				return errors.New(w.Body.String())
			}
			return nil
		},
		"WebSocket consumer": func(_ *streams.Stream, name, offer string) error {
			tr := &ws.Transport{Request: httptest.NewRequest("GET", "/api/ws?src="+name, nil)}
			return asyncHandler(tr, &ws.Message{Type: "webrtc/offer", Value: offer})
		},
		"WebSocket producer": func(_ *streams.Stream, name, offer string) error {
			tr := &ws.Transport{Request: httptest.NewRequest("GET", "/api/ws?dst="+name, nil)}
			return asyncHandler(tr, &ws.Message{Type: "webrtc/offer", Value: offer})
		},
	}

	serverAPI, err := webrtc.NewServerAPI("", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	defer func(f func(bool) (*pion.PeerConnection, error)) { PeerConnection = f }(PeerConnection)

	for handlerName, handler := range handlers {
		for offerName, offer := range offers {
			t.Run(handlerName+"/"+offerName, func(t *testing.T) {
				var pc *pion.PeerConnection
				PeerConnection = func(bool) (*pion.PeerConnection, error) {
					var err error
					pc, err = serverAPI.NewPeerConnection(pion.Configuration{})
					return pc, err
				}

				stream, err := streams.New("test_failed_offer")
				if err != nil {
					t.Fatal(err)
				}
				defer streams.Delete("test_failed_offer")

				stream.AddProducer(&testCamera{core.Connection{Medias: []*core.Media{{
					Kind:      core.KindVideo,
					Direction: core.DirectionRecvonly,
					Codecs:    []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
				}}}})

				if err = handler(stream, "test_failed_offer", offer); err == nil {
					t.Fatal("offer was accepted")
				}

				if pc == nil {
					t.Fatal("offer failed before the connection was created")
				}
				defer pc.Close()

				if state := pc.ConnectionState(); state != pion.PeerConnectionStateClosed {
					t.Fatalf("connection state = %s, want closed", state)
				}

				// the stream is notified from another goroutine
				deadline := time.Now().Add(5 * time.Second)
				for connections(t, stream) > 1 {
					if time.Now().After(deadline) {
						t.Fatal("connection was not removed from the stream")
					}
					time.Sleep(10 * time.Millisecond)
				}
			})
		}
	}
}

// connections returns the number of the stream producers and consumers,
// one of them is the camera.
func connections(t *testing.T, stream *streams.Stream) int {
	b, err := json.Marshal(stream)
	if err != nil {
		t.Fatal(err)
	}

	var info struct {
		Producers []json.RawMessage `json:"producers"`
		Consumers []json.RawMessage `json:"consumers"`
	}
	if err = json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}

	return len(info.Producers) + len(info.Consumers)
}
