package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	pion "github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func webRTCMediaScenarios(root, binary string) []testCase {
	return []testCase{
		{"WebRTCWHIPPublish", func(t *scenario) { webRTCWHIPPublish(t, root, binary) }},
		{"WebRTCWHEPFixedUDP", func(t *scenario) { webRTCWHEPPlayback(t, root, binary, false) }},
		{"WebRTCTURNRelay", func(t *scenario) { webRTCWHEPPlayback(t, root, binary, true) }},
		{"WebRTCWHEPSource", func(t *scenario) { webRTCSource(t, root, binary, false) }},
		{"WebRTCWebSocketSource", func(t *scenario) { webRTCSource(t, root, binary, true) }},
	}
}

// Exercise the native go2rtc WebRTC client, not only its server. The RTSP
// output of the relayed stream is recorded and decoded by FFmpeg/FFprobe.
func webRTCSource(t *scenario, root, binary string, ws bool) {
	s := newWebRTCConfiguredServer(t, root, binary, nil, "", map[string]any{
		"loopback": true, "networks": []string{"udp4"}, "ips": []string{"127.0.0.1"},
	}, func(s *server, c map[string]any) {
		streams := c["streams"].(map[string]any)
		streams["base"] = "ffmpeg:fixture.mp4#video=copy#audio=pcma"
		url := s.api("webrtc", "src", "base")
		if ws {
			url = "ws" + strings.TrimPrefix(s.api("ws", "src", "base"), "http")
		}
		streams["webrtc_relay"] = "webrtc:" + url
	})
	s.check(t, "webrtc-relay", s.rtspInput("webrtc_relay"), mediaSpec{video: "h264", audio: "pcm_alaw", width: 160, height: 120, rate: 8000}, 2.5)
}

func webRTCWHIPPublish(t *scenario, root, binary string) {
	s := newWebRTCServer(t, root, binary, nil, true, "")
	// Use the real FFmpeg fixture tone, encoded as G.711 A-law.
	audio := ffmpeg(t, s.dir, "whip-audio", "-i", "fixture.mp4", "-vn", "-ar", "8000", "-ac", "1", "-c:a", "pcm_alaw", "-f", "alaw", "-")
	require(t, len(audio) >= 8000, "bad WHIP audio fixture: %d bytes", len(audio))
	audio = audio[:len(audio)/160*160]
	pc := webRTCNewPeer(t, pion.Configuration{})
	track, err := pion.NewTrackLocalStaticSample(pion.RTPCodecCapability{MimeType: pion.MimeTypePCMA, ClockRate: 8000}, "tone", "fixture")
	must(t, err)
	tr, err := pc.AddTransceiverFromTrack(track, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionSendonly})
	must(t, err)
	must(t, tr.SetCodecPreferences([]pion.RTPCodecParameters{{RTPCodecCapability: pion.RTPCodecCapability{MimeType: pion.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8}}))
	sender := tr.Sender()
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	answer := webRTCWHIP(t, s, pc)
	must(t, pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: answer}))
	eventually(t, waitTimeout, "WHIP connected", func() bool { return pc.ConnectionState() == pion.PeerConnectionStateConnected })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for i := 0; ; i = (i + 160) % len(audio) {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-ticker.C:
				if err := track.WriteSample(media.Sample{Data: audio[i : i+160], Duration: 20 * time.Millisecond}); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			must(t, err)
		case <-time.After(5 * time.Second):
			_ = pc.Close()
			t.failf("WHIP audio writer did not stop")
		}
	}()
	s.check(t, "whip-published", s.rtspInput("rtsp_push"), mediaSpec{audio: "pcm_alaw", rate: 8000}, 2.5)
}

func webRTCWHEP(t *scenario, s *server, pc *pion.PeerConnection) {
	offer := webRTCOffer(t, pc)
	must(t, os.WriteFile(filepath.Join(s.dir, "offer.sdp"), []byte(offer), 0600))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.api("webrtc", "src", "base"), strings.NewReader(offer))
	must(t, err)
	req.Header.Set("Content-Type", "application/sdp")
	res, err := localHTTPClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	must(t, err)
	require(t, res.StatusCode == http.StatusCreated, "WHEP HTTP %d: %s", res.StatusCode, b)
	must(t, os.WriteFile(filepath.Join(s.dir, "answer.sdp"), b, 0600))
	must(t, pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: string(b)}))
}

func webRTCWHEPPlayback(t *scenario, root, binary string, relay bool) {
	config := pion.Configuration{}
	var fixture *iceFixture
	if relay {
		fixture = newICEFixture(t)
		// Only the client uses TURN. A host-host fallback must not be possible.
		config.ICEServers = fixture.servers[1:]
		config.ICETransportPolicy = pion.ICETransportPolicyRelay
	}
	port := webRTCFreePort(t)
	s := newWebRTCServer(t, root, binary, nil, true, fmt.Sprintf("127.0.0.1:%d/udp", port))
	pc := webRTCNewPeer(t, config)
	_, err := pc.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly})
	must(t, err)
	packets := make(chan error, 1)
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		if !strings.EqualFold(track.Codec().MimeType, pion.MimeTypeH264) {
			packets <- fmt.Errorf("unexpected codec: %s", track.Codec().MimeType)
			return
		}
		for i := 0; i < 10; i++ {
			p, _, err := track.ReadRTP()
			if err != nil || len(p.Payload) == 0 {
				packets <- fmt.Errorf("invalid WHEP video packet: %v", err)
				return
			}
		}
		packets <- nil
	})
	webRTCWHEP(t, s, pc)
	select {
	case err := <-packets:
		must(t, err)
	case <-time.After(waitTimeout):
		t.failf("no WHEP video")
	}
	pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	must(t, err)
	require(t, pair != nil && pair.Remote.Typ == pion.ICECandidateTypeHost && int(pair.Remote.Port) == port, "wrong fixed UDP candidate: %v", pair)
	if relay {
		require(t, pair.Local.Typ == pion.ICECandidateTypeRelay, "expected TURN relay, got %v", pair)
		require(t, fixture.turnDials.Load() == 1, "unexpected TURN connections: %d", fixture.turnDials.Load())
	} else {
		require(t, pair.Local.Typ == pion.ICECandidateTypeHost, "expected direct host candidate, got %v", pair)
	}
}
