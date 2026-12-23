package webrtc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/sdp/v3"
	pion "github.com/pion/webrtc/v4"
)

// kinesisSignaling starts a stand-in for the Kinesis signalling server. It
// runs serve on the first connection, and closes that connection when serve
// returns, when the returned func is called, or when the test ends. Closing
// it ends kinesisClient's read loop, so a stuck client always returns.
func kinesisSignaling(t *testing.T, serve func(ws *websocket.Conn)) (string, func()) {
	t.Helper()

	conns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conns <- ws
		defer ws.Close()
		serve(ws)
	}))
	t.Cleanup(srv.Close)

	closeConn := func() {
		select {
		case ws := <-conns:
			_ = ws.Close()
			conns <- ws
		default:
		}
	}
	t.Cleanup(closeConn)

	return "ws" + strings.TrimPrefix(srv.URL, "http"), closeConn
}

// startKinesisClient runs kinesisClient against rawURL in the background. Its
// cleanup closes the signalling connection first, then waits for the client.
func startKinesisClient(t *testing.T, rawURL string, closeSignaling func()) <-chan kinesisResult {
	t.Helper()

	results := make(chan kinesisResult, 1)
	done := make(chan struct{})
	var last kinesisResult
	go func() {
		prod, err := kinesisClient(rawURL, url.Values{}, "kinesis", nil)
		last = kinesisResult{prod, err}
		close(done)
		results <- last
	}()
	t.Cleanup(func() {
		closeSignaling()
		select {
		case <-done:
			if last.prod != nil {
				_ = last.prod.Stop()
			}
		case <-time.After(5 * time.Second):
			t.Error("kinesisClient did not return after its signalling connection closed")
		}
	})
	return results
}

type kinesisResult struct {
	prod core.Producer
	err  error
}

func skipWithoutNetwork(t *testing.T) {
	// webrtc.NewAPI leaves out loopback, so with no other address nothing can
	// gather a candidate
	if len((*webrtc.Filters)(nil).NetIPs()) == 0 {
		t.Skip("no non-loopback network interface to gather ICE candidates on")
	}
}

func readOffer(ws *websocket.Conn) (string, error) {
	var req kinesisRequest
	if err := ws.ReadJSON(&req); err != nil {
		return "", err
	}
	if req.Action != "SDP_OFFER" {
		return "", fmt.Errorf("first message is %q, want SDP_OFFER", req.Action)
	}
	var sd pion.SessionDescription
	if err := json.Unmarshal(req.Payload, &sd); err != nil {
		return "", err
	}
	return sd.SDP, nil
}

func writeKinesis(ws *websocket.Conn, messageType string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return ws.WriteJSON(kinesisResponse{Type: messageType, Payload: b})
}

// The offer must advertise trickle ICE, and candidates must then follow it
// as separate messages, which is what the advertisement promises.
func TestKinesisOfferAdvertisesTrickle(t *testing.T) {
	skipWithoutNetwork(t)

	type signaling struct {
		offer     string
		candidate string
		err       error
	}
	got := make(chan signaling, 1)

	rawURL, closeSignaling := kinesisSignaling(t, func(ws *websocket.Conn) {
		var s signaling
		defer func() { got <- s }()

		_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))

		if s.offer, s.err = readOffer(ws); s.err != nil {
			return
		}
		for s.candidate == "" {
			var req kinesisRequest
			if s.err = ws.ReadJSON(&req); s.err != nil {
				return
			}
			if req.Action != "ICE_CANDIDATE" {
				continue
			}
			var ci pion.ICECandidateInit
			if s.err = json.Unmarshal(req.Payload, &ci); s.err != nil {
				return
			}
			s.candidate = ci.Candidate
		}
	})

	startKinesisClient(t, rawURL, closeSignaling)

	var s signaling
	select {
	case s = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("signalling server got no offer and candidate in time")
	}
	if s.err != nil {
		t.Fatal(s.err)
	}
	if !sessionTrickle(t, s.offer) {
		t.Fatalf("offer has no session-level a=ice-options:trickle\n%s", s.offer)
	}
	if s.candidate == "" {
		t.Fatal("no ICE_CANDIDATE followed the offer")
	}
	if _, err := ice.UnmarshalCandidate(s.candidate); err != nil {
		t.Fatalf("trickled candidate %q: %v", s.candidate, err)
	}
}

// An answer that carries no candidates, with the answerer's candidates
// trickled after it, must still connect. The answerer is told none of the
// client's candidates, so only the client can start the connectivity checks,
// and only with the trickled candidates.
func TestKinesisTrickledAnswerConnects(t *testing.T) {
	skipWithoutNetwork(t)

	api, err := webrtc.NewAPI()
	if err != nil {
		t.Fatal(err)
	}
	answerer, err := api.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = answerer.Close() })

	// the client's own report is not enough: the answerer must connect too
	connected := make(chan struct{})
	var once sync.Once
	answerer.OnConnectionStateChange(func(state pion.PeerConnectionState) {
		if state == pion.PeerConnectionStateConnected {
			once.Do(func() { close(connected) })
		}
	})

	serverErr := make(chan error, 1)
	rawURL, closeSignaling := kinesisSignaling(t, func(ws *websocket.Conn) {
		err := answerWithTrickle(ws, answerer)
		serverErr <- err
		if err != nil {
			return // closing the connection ends the client's wait
		}
		// ignore the client's own candidates until it hangs up
		for {
			var req kinesisRequest
			if ws.ReadJSON(&req) != nil {
				return
			}
		}
	})

	results := startKinesisClient(t, rawURL, closeSignaling)

	var res kinesisResult
	select {
	case res = <-results:
	case <-time.After(4 * time.Second):
		t.Fatal("kinesisClient did not connect in time")
	}

	// the answerer's error, if any, is the cause of the client's
	select {
	case err = <-serverErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("answerer did not finish its answer")
	}

	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.prod == nil {
		t.Fatal("kinesisClient returned no producer")
	}

	select {
	case <-connected:
	case <-time.After(4 * time.Second):
		t.Fatal("answerer did not reach connected")
	}
}

func answerWithTrickle(ws *websocket.Conn, answerer *pion.PeerConnection) error {
	_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))

	offer, err := readOffer(ws)
	if err != nil {
		return err
	}
	_ = ws.SetReadDeadline(time.Time{})

	// drop whatever candidates the offer already carries
	var lines []string
	for _, line := range strings.SplitAfter(offer, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") && !strings.HasPrefix(line, "a=end-of-candidates") {
			lines = append(lines, line)
		}
	}

	err = answerer.SetRemoteDescription(pion.SessionDescription{
		Type: pion.SDPTypeOffer, SDP: strings.Join(lines, ""),
	})
	if err != nil {
		return err
	}

	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		return err
	}
	if strings.Contains(answer.SDP, "a=candidate:") {
		return errors.New("answer already carries candidates")
	}
	if err = writeKinesis(ws, "SDP_ANSWER", answer); err != nil {
		return err
	}

	// gathering starts only now, after the answer has gone
	answerer.OnICECandidate(func(c *pion.ICECandidate) {
		if c != nil {
			_ = writeKinesis(ws, "ICE_CANDIDATE", c.ToJSON())
		}
	})
	return answerer.SetLocalDescription(answer)
}

// sessionTrickle reports whether the session section has exactly
// a=ice-options:trickle
func sessionTrickle(t *testing.T, offer string) bool {
	t.Helper()
	sd := &sdp.SessionDescription{}
	if err := sd.Unmarshal([]byte(offer)); err != nil {
		t.Fatal(err)
	}
	v, ok := sd.Attribute("ice-options")
	return ok && v == "trickle"
}
