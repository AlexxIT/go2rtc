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
		case <-time.After(2 * time.Second):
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
	connectWithAnswerer(t, answerWithTrickle)
}

// Candidates that the remote sends before its answer must not be lost. The
// answerer sends all of its candidates before the answer, so the client can
// only connect if it keeps them until the answer arrives. They are exactly
// maxEarlyCandidates, the most the client accepts, and the usable ones sit
// between an unusable first, a malformed second and an unusable last. A
// rejected answer comes before the real one.
func TestKinesisEarlyCandidatesAreKept(t *testing.T) {
	connectWithAnswerer(t, answerWithEarlyCandidates)
}

// A remote that keeps sending candidates and never answers must make the
// client fail, not hold every candidate while it waits.
func TestKinesisTooManyEarlyCandidates(t *testing.T) {
	serverErr := make(chan error, 1)
	rawURL, closeSignaling := kinesisSignaling(t, func(ws *websocket.Conn) {
		_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err := readOffer(ws)
		for i := 0; err == nil && i <= maxEarlyCandidates; i++ {
			err = writeCandidate(ws, unusableCandidate(i))
		}
		serverErr <- err
		if err != nil {
			return
		}
		// keep the connection open, so only the overflow can end the client
		_ = ws.SetReadDeadline(time.Time{})
		drainKinesis(ws)
	})

	results := startKinesisClient(t, rawURL, closeSignaling)

	var res kinesisResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("kinesisClient did not return after too many early candidates")
	}

	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatal(err)
		}
	default:
	}

	if res.err == nil || !strings.Contains(res.err.Error(), "too many candidates before answer") {
		t.Fatalf("err = %v, want too many candidates before answer", res.err)
	}
	if res.prod != nil {
		t.Fatal("kinesisClient returned a producer with its error")
	}
}

// connectWithAnswerer runs kinesisClient against a pion answerer that answers
// the offer with answer, and requires both ends to reach connected.
func connectWithAnswerer(t *testing.T, answer func(ws *websocket.Conn, answerer *pion.PeerConnection, deadline time.Time) error) {
	t.Helper()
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

	// one deadline for every wait, to stay inside the package test timeout
	deadline := time.Now().Add(3 * time.Second)

	serverErr := make(chan error, 1)
	rawURL, closeSignaling := kinesisSignaling(t, func(ws *websocket.Conn) {
		err := answer(ws, answerer, deadline)
		serverErr <- err
		if err != nil {
			return // closing the connection ends the client's wait
		}
		drainKinesis(ws)
	})

	results := startKinesisClient(t, rawURL, closeSignaling)

	var res kinesisResult
	select {
	case res = <-results:
	case <-time.After(time.Until(deadline)):
		t.Fatal("kinesisClient did not connect in time")
	}

	// the answerer's error, if any, is the cause of the client's
	select {
	case err = <-serverErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Until(deadline)):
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
	case <-time.After(time.Until(deadline)):
		t.Fatal("answerer did not reach connected")
	}
}

// answerWithTrickle sends the answer first, then the answerer's candidates.
func answerWithTrickle(ws *websocket.Conn, answerer *pion.PeerConnection, deadline time.Time) error {
	answer, err := prepareAnswer(ws, answerer, deadline)
	if err != nil {
		return err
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

// answerWithEarlyCandidates sends maxEarlyCandidates candidates, the
// answerer's own among them, then an answer the client rejects, and only
// then the real answer.
func answerWithEarlyCandidates(ws *websocket.Conn, answerer *pion.PeerConnection, deadline time.Time) error {
	answer, err := prepareAnswer(ws, answerer, deadline)
	if err != nil {
		return err
	}

	// pion ends gathering with a nil candidate; closing the channel after the
	// last append makes own safe to read once it is closed
	var own []string
	gathered := make(chan struct{})
	answerer.OnICECandidate(func(c *pion.ICECandidate) {
		if c == nil {
			close(gathered)
			return
		}
		own = append(own, c.ToJSON().Candidate)
	})
	if err = answerer.SetLocalDescription(answer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-time.After(time.Until(deadline)):
		return errors.New("answerer did not finish gathering")
	}

	if len(own) == 0 {
		return errors.New("answerer gathered no candidates")
	}

	padding := maxEarlyCandidates - len(own) - 3
	if padding < 0 {
		return fmt.Errorf("answerer gathered %d candidates, too many to send %d", len(own), maxEarlyCandidates)
	}

	candidates := []string{unusableCandidate(0), "candidate:not-a-candidate"}
	for i := 1; i <= padding; i++ {
		candidates = append(candidates, unusableCandidate(i))
	}
	candidates = append(candidates, own...)
	candidates = append(candidates, unusableCandidate(padding+1))

	for _, candidate := range candidates {
		if err = writeCandidate(ws, candidate); err != nil {
			return err
		}
	}

	// an answer the client rejects must not cost it the candidates it holds
	bad := pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: "not an answer"}
	if err = writeKinesis(ws, "SDP_ANSWER", bad); err != nil {
		return err
	}

	// the answer from CreateAnswer, which carries no candidates
	return writeKinesis(ws, "SDP_ANSWER", answer)
}

// prepareAnswer reads the client's offer, drops the candidates it carries,
// and returns an answer that carries none either.
func prepareAnswer(ws *websocket.Conn, answerer *pion.PeerConnection, deadline time.Time) (pion.SessionDescription, error) {
	_ = ws.SetReadDeadline(deadline)

	offer, err := readOffer(ws)
	if err != nil {
		return pion.SessionDescription{}, err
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
		return pion.SessionDescription{}, err
	}

	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		return pion.SessionDescription{}, err
	}
	if strings.Contains(answer.SDP, "a=candidate:") {
		return pion.SessionDescription{}, errors.New("answer already carries candidates")
	}
	return answer, nil
}

// unusableCandidate is a valid host candidate in TEST-NET-1 (RFC 5737), which
// is never reachable
func unusableCandidate(i int) string {
	return fmt.Sprintf("candidate:%d 1 udp 2130706431 192.0.2.1 %d typ host", 1000+i, 10000+i)
}

func writeCandidate(ws *websocket.Conn, candidate string) error {
	return writeKinesis(ws, "ICE_CANDIDATE", pion.ICECandidateInit{Candidate: candidate})
}

// drainKinesis ignores the client's messages until it hangs up
func drainKinesis(ws *websocket.Conn) {
	for {
		var req kinesisRequest
		if ws.ReadJSON(&req) != nil {
			return
		}
	}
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
