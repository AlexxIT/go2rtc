package webrtc

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api/ws"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
)

// lakeShim is a stand-in for the bridge shim and the gateway behind it: a
// local peer that sends H265.
type lakeShim struct {
	url    string
	track  *pion.TrackLocalStaticRTP
	conn   chan *websocket.Conn
	closed chan struct{} // go2rtc closed the websocket
	pli    chan struct{} // go2rtc asked for a keyframe
}

func newLakeShim(t *testing.T) *lakeShim {
	t.Helper()
	track, err := pion.NewTrackLocalStaticRTP(pion.RTPCodecCapability{MimeType: pion.MimeTypeH265}, "video", "lake")
	if err != nil {
		t.Fatal(err)
	}
	api, err := webrtc.NewAPI()
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })

	shim := &lakeShim{track: track, conn: make(chan *websocket.Conn, 1), closed: make(chan struct{}), pli: make(chan struct{}, 1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		var offer ws.Message
		if err = conn.ReadJSON(&offer); err != nil || offer.Type != "webrtc/offer" {
			t.Errorf("offer %q: %v", offer.Type, err)
			return
		}
		if err = pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeOffer, SDP: offer.String()}); err != nil {
			t.Errorf("remote description: %v", err)
			return
		}
		sender, err := pc.AddTrack(track)
		if err != nil {
			t.Errorf("add track: %v", err)
			return
		}
		go func() {
			for {
				pkts, _, err := sender.ReadRTCP()
				if err != nil {
					return
				}
				for _, pkt := range pkts {
					if _, ok := pkt.(*rtcp.PictureLossIndication); ok {
						select {
						case shim.pli <- struct{}{}:
						default:
						}
					}
				}
			}
		}()
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			t.Errorf("answer: %v", err)
			return
		}
		gathered := pion.GatheringCompletePromise(pc)
		if err = pc.SetLocalDescription(answer); err != nil {
			t.Errorf("local description: %v", err)
			return
		}
		<-gathered
		_ = conn.WriteJSON(&ws.Message{Type: "webrtc/answer", Value: pc.LocalDescription().SDP})
		shim.conn <- conn
		for {
			if _, _, err = conn.ReadMessage(); err != nil {
				close(shim.closed)
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	shim.url = "webrtc:ws" + strings.TrimPrefix(srv.URL, "http") + "#format=lake"
	return shim
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not end", what)
	}
}

func startProducer(prod core.Producer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_ = prod.Start()
		close(done)
	}()
	return done
}

func TestLakeClientReordersLatePackets(t *testing.T) {
	shim := newLakeShim(t)
	prod, err := streamsHandler(shim.url)
	if err != nil {
		t.Fatal(err)
	}

	medias := prod.GetMedias()
	i := slices.IndexFunc(medias, func(m *core.Media) bool { return m.Kind == core.KindVideo })
	if i < 0 || len(medias[i].Codecs) == 0 {
		t.Fatalf("no video in %v", medias)
	}
	codec := medias[i].Codecs[slices.IndexFunc(medias[i].Codecs, func(c *core.Codec) bool { return c.Name == core.CodecH265 })]
	recv, err := prod.GetTrack(medias[i], codec)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan uint16, 1024)
	sender := core.NewSender(medias[i], codec)
	sender.Handler = func(p *rtp.Packet) { got <- p.SequenceNumber }
	sender.HandleRTP(recv)
	done := startProducer(prod)

	// 2 comes 300 packets late, past Pion's default window of 64.
	send := func(seq uint16) {
		p := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: 90000}, Payload: []byte{2, 1, 7}}
		if err := shim.track.WriteRTP(p); err != nil {
			t.Fatal(err)
		}
	}
	send(1)
	for seq := uint16(3); seq <= 300; seq++ {
		send(seq)
	}
	send(2)

	for want := uint16(1); want <= 300; want++ {
		select {
		case seq := <-got:
			if seq != want {
				t.Fatalf("got packet %d, want %d", seq, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no packet %d", want)
		}
	}

	// A viewer that joins later gets a keyframe.
	recv.RequestKeyframe()
	waitClosed(t, shim.pli, "wait for a keyframe request")

	// go2rtc stops the producer: the shim must see it.
	_ = prod.Stop()
	waitClosed(t, shim.closed, "signaling websocket")
	waitClosed(t, done, "producer")
}

// The shim closes the websocket when the Agora session ends. The producer
// must end too, so go2rtc connects again.
func TestLakeClientEndsWithSignaling(t *testing.T) {
	shim := newLakeShim(t)
	prod, err := streamsHandler(shim.url)
	if err != nil {
		t.Fatal(err)
	}
	done := startProducer(prod)
	_ = (<-shim.conn).Close()
	waitClosed(t, done, "producer")
}

func TestLakeClientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var offer ws.Message
		_ = conn.ReadJSON(&offer)
		_ = conn.WriteJSON(&ws.Message{Type: "error", Value: "camera is offline"})
	}))
	defer srv.Close()
	_, err := lakeClient("ws" + strings.TrimPrefix(srv.URL, "http"))
	if err == nil || !strings.Contains(err.Error(), "connect failed: camera is offline") {
		t.Fatalf("err = %v", err)
	}
}

// A shim that never answers must not hold the dial open.
func TestLakeClientTimeout(t *testing.T) {
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				close(closed)
				return
			}
		}
	}))
	defer srv.Close()

	old := lakeTimeout
	lakeTimeout = 200 * time.Millisecond
	defer func() { lakeTimeout = old }()

	if _, err := lakeClient("ws" + strings.TrimPrefix(srv.URL, "http")); err == nil {
		t.Fatal("no error")
	}
	waitClosed(t, closed, "signaling websocket")
}
