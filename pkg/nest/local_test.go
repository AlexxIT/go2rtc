package nest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/encoding/protowire"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func response(code int, v any) (*http.Response, error) {
	b, err := json.Marshal(v)
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(b))}, err
}

func TestLocalCandidate(t *testing.T) {
	ip := net.IPv4(192, 0, 2, 1)
	valid := "a=candidate:1 1 udp 1 192.0.2.1 5004 typ host"
	for _, v := range []string{
		"a=candidate:2 1 udp 1 192.0.2.5 5004 typ host",
		"a=candidate:3 1 udp 1 192.0.2.1 5004 typ relay",
		"a=candidate:4 1 udp 1 192.0.2.1 5004 typ srflx raddr 192.0.2.1 rport 80",
		"a=candidate:5 1 tcp 1 192.0.2.1 5004 typ host tcptype active",
		"a=candidate:invalid",
	} {
		if _, err := localAnswer(v, ip); err == nil {
			t.Errorf("accepted %s", v)
		}
		if got, err := localAnswer(v+"\r\n"+valid, ip); err != nil || got != valid+"\r\n" {
			t.Fatalf("mixed answer: %q, %v", got, err)
		}
	}
	bind := net.IPv4(192, 0, 2, 2)
	pair := &pion.ICECandidatePair{Local: &pion.ICECandidate{Address: bind.String(), Typ: pion.ICECandidateTypeHost, Protocol: pion.ICEProtocolUDP}, Remote: &pion.ICECandidate{Address: ip.String(), Typ: pion.ICECandidateTypeHost, Protocol: pion.ICEProtocolUDP}}
	if !isDirect(pair, bind, ip) || isDirect(pair, ip, bind) || isDirect(nil, bind, ip) {
		t.Fatal("peer check")
	}
	pair.Remote.Typ = pion.ICECandidateTypeRelay
	if isDirect(pair, bind, ip) {
		t.Fatal("relay passed")
	}
}

func TestLocalCredentials(t *testing.T) {
	count := 0
	f := foyer{http: &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.Header.Get("Authorization") != "Bearer refreshed" {
			t.Error("wrong token")
		}
		return response(401, []string{"secret"})
	})}}
	f.token = func() (string, error) { return "", errors.New("secret") }
	if err := f.intent(context.Background()); err == nil || strings.Contains(err.Error(), "secret") || count != 0 {
		t.Fatal("token read")
	}
	f.token = func() (string, error) { return "refreshed", nil }
	if err := f.intent(context.Background()); err == nil || strings.Contains(err.Error(), "secret") || count != 1 {
		t.Fatal("auth response")
	}
}

func TestLocalStream(t *testing.T) {
	t.Run("modern no video", func(t *testing.T) { testStream(t, false, "modern") })
	t.Run("modern", func(t *testing.T) { testStream(t, true, "modern") })
	t.Run("automatic negotiation", func(t *testing.T) { testStream(t, true, "auto") })
	t.Run("both tracks", func(t *testing.T) { testStream(t, true, "legacy") })
	t.Run("no video", func(t *testing.T) { testStream(t, false, "legacy") })
}

func testStream(t *testing.T, sendVideo bool, profile string) {
	modern := profile != "legacy"
	loop := net.ParseIP("127.0.0.1")
	pc, err := localPeer(loop, loop, modern)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	var joins, ends, intents atomic.Int32
	var video, audio *pion.TrackLocalStaticRTP
	f := &foyer{Local: Local{DeviceID: "test-device", StreamID: "test-stream", Profile: profile}, token: func() (string, error) { return "fake", nil }}
	f.http = &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer fake" {
			t.Fatal("bad headers")
		}
		var args []any
		binary := r.Header.Get("Content-Type") == "application/x-protobuf"
		if binary {
			if !modern || r.Header.Get("Foyer-Gha-Environment") == "" || r.Header.Get("X-Ios-Bundle-Identifier") != "com.google.Chromecast" {
				t.Fatal("unexpected binary offer")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			n, kind, k := protowire.ConsumeTag(data)
			if n != 1 || kind != protowire.BytesType || k < 0 {
				t.Fatal("expected SDP")
			}
			offer, size := protowire.ConsumeString(data[k:])
			if size < 0 || string(data[k+size:]) != "\x12\x0btest-stream\x1a\x05offer\x28\x01\x30\x01\x40\x02" {
				t.Fatal("wrong binary offer fields")
			}
			if !strings.Contains(offer, "profile-level-id=640c1f") || !strings.Contains(offer, "profile-level-id=42e01f") || !strings.Contains(offer, "a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01") || !strings.Contains(offer, "a=extmap:2 urn:ietf:params:rtp-hdrext:ssrc-audio-level") || strings.Contains(offer, "a=ice-options:") {
				t.Fatal("incompatible SDP")
			}
			args = []any{offer, "test-stream", "offer", nil, true, nil, nil, float64(2)}
		} else {
			if r.Header.Get("Content-Type") != "application/json+protobuf" {
				t.Fatal("bad content type")
			}
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
				t.Fatal(err)
			}
		}
		switch r.URL.String() {
		case foyerURL + "SendCameraViewIntent":
			intents.Add(1)
			return response(200, []any{})
		case foyerURL + "JoinStream":
			if args[1] != "test-stream" {
				t.Fatal("wrong device")
			}
			if args[2] == "end" {
				if args[3] != "test-session" {
					t.Error("end wrong session")
				}
				ends.Add(1)
				return response(200, []any{nil, nil, nil, 1})
			}
			if args[2] != "offer" || args[4] != true || args[7] != float64(2) {
				t.Fatal("not a local offer")
			}
			if !binary && modern {
				if profile != "auto" {
					t.Fatal("unexpected legacy offer")
				}
				return response(500, []any{13, "incompatible offer"})
			}
			joins.Add(1)
			if err := pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeOffer, SDP: args[0].(string)}); err != nil {
				t.Fatal(err)
			}
			audio, err = pion.NewTrackLocalStaticRTP(pion.RTPCodecCapability{MimeType: pion.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "fake")
			if err != nil {
				t.Fatal(err)
			}
			capability := pion.RTPCodecCapability{MimeType: pion.MimeTypeH264, ClockRate: 90000}
			if modern {
				capability.SDPFmtpLine = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640c1f"
			}
			video, err = pion.NewTrackLocalStaticRTP(capability, "video", "fake")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pc.AddTrack(audio); err != nil {
				t.Fatal(err)
			}
			if _, err := pc.AddTrack(video); err != nil {
				t.Fatal(err)
			}
			a, err := pc.CreateAnswer(nil)
			if err != nil {
				t.Fatal(err)
			}
			done := pion.GatheringCompletePromise(pc)
			if err := pc.SetLocalDescription(a); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("ICE")
			}
			pc.OnConnectionStateChange(func(state pion.PeerConnectionState) {
				if state != pion.PeerConnectionStateConnected {
					return
				}
				// Start the call with a packet on each active track.
				if err := audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2}, Payload: []byte{0xf8, 0xff, 0xfe}}); err != nil {
					t.Error(err)
				}
				if sendVideo {
					if err := video.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2}, Payload: []byte{0x65, 1}}); err != nil {
						t.Error(err)
					}
				}
			})
			if binary {
				body := stringField(nil, 1, pc.LocalDescription().SDP)
				body = append(body, []byte("\x12\x06answer\x1a\x0ctest-session")...)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			return response(200, []any{pc.LocalDescription().SDP, "answer", "test-session"})
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}
	timeout := 3 * time.Second
	if !sendVideo {
		timeout = time.Second
	}
	src, err := f.dial(loop, loop, timeout)
	if !sendVideo {
		if err == nil {
			src.Stop()
			t.Fatal("accepted audio without video")
		}
		if !strings.Contains(err.Error(), "timed out") || ends.Load() != 1 {
			t.Fatalf("missing video: %v, ends: %d", err, ends.Load())
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer src.Stop()
	done := make(chan error, 1)
	go func() { done <- src.Start() }()
	var consumers sync.WaitGroup
	for _, tc := range []struct {
		kind  string
		track *pion.TrackLocalStaticRTP
		data  []byte
	}{
		{core.KindVideo, video, []byte{0x65, 1, 2, 3}},
		{core.KindAudio, audio, []byte{0xf8, 0xff, 0xfe}},
	} {
		var receiver *core.Receiver
		for _, m := range src.GetMedias() {
			if m.Kind == tc.kind && m.Direction == core.DirectionRecvonly {
				if modern && tc.kind == core.KindVideo && m.Codecs[0].PayloadType != 96 {
					t.Fatalf("selected video payload type %d, expected 96", m.Codecs[0].PayloadType)
				}
				receiver, err = src.GetTrack(m, m.Codecs[0])
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		if receiver == nil {
			t.Fatalf("no %s", tc.kind)
		}
		sinks := []chan *core.Packet{make(chan *core.Packet, 6), make(chan *core.Packet, 6)}
		for _, sink := range sinks {
			node := &core.Node{Input: func(p *core.Packet) { sink <- p }}
			node.WithParent(&receiver.Node)
		}
		consumers.Go(func() {
			for i := 1; i <= 4; i++ {
				if err := tc.track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Timestamp: uint32(i * 3000), SequenceNumber: uint16(i), Marker: true}, Payload: tc.data}); err != nil {
					t.Error(err)
					return
				}
			}
			for _, sink := range sinks {
				for i := 1; i <= 4; i++ {
					select {
					case p := <-sink:
						if p.Timestamp != uint32(i*3000) || p.SequenceNumber != uint16(i) || !bytes.Equal(p.Payload, tc.data) {
							t.Errorf("%s changed", tc.kind)
						}
					case <-time.After(3 * time.Second):
						t.Errorf("missing %s", tc.kind)
						return
					}
				}
			}
		})
	}
	consumers.Wait()
	if err := src.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("producer stuck")
	}
	wantIntents := int32(1)
	if profile == "modern" {
		wantIntents = 0
	}
	if intents.Load() != wantIntents || joins.Load() != 1 || ends.Load() != 1 {
		t.Fatal("lifecycle")
	}
}

func TestNoProfileRetry(t *testing.T) {
	loop := net.ParseIP("127.0.0.1")
	for _, code := range []int{401, 403, 429, 500, 503} {
		var joins int
		f := foyer{token: func() (string, error) { return "fake", nil }}
		f.http = &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == foyerURL+"SendCameraViewIntent" {
				return response(200, []any{})
			}
			joins++
			return response(code, []any{7, "private details"})
		})}
		if _, err := f.dial(loop, loop, time.Second); err == nil || strings.Contains(err.Error(), "private details") || joins != 1 {
			t.Fatalf("HTTP %d: %d joins, error %v", code, joins, err)
		}
	}
}

func TestModernAnswer(t *testing.T) {
	for _, data := range []string{"", "\x0a\x08short", "\x0a\x02ok\x12\x06answer", "\x0a\x02ok\x12\x06answer\x1a\x02id\x40\x01", "\x0a\x02ok\x12\x05offer\x1a\x02id"} {
		if _, err := new(foyer).readAnswer([]byte(data)); err == nil {
			t.Fatal("invalid JoinStream reply accepted")
		}
	}
	f := new(foyer)
	offer, err := f.readAnswer([]byte("\x0a\x02ok\x12\x06answer\x1a\x02id\x20\x01"))
	if err != nil || offer != "ok" || f.session != "id" {
		t.Fatal("unknown fields should be ignored")
	}
}
