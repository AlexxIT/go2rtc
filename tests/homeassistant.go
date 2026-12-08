package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	pion "github.com/pion/webrtc/v4"
	"golang.org/x/net/websocket"
)

// Contracts exercised by HA Core's go2rtc integration (go2rtc-client 0.4.0).
func homeAssistant(t *scenario, root, binary string) {
	socketDir, err := os.MkdirTemp("", "go2rtc-ha-")
	must(t, err)
	t.cleanup(func() { _ = os.RemoveAll(socketDir) })
	socket := filepath.Join(socketDir, "api.sock")
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	transport := &http.Transport{DialContext: dial}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	const user, password = "ha-user", "ha-password"
	const host = "http://localhost"
	const camera = "camera.test"

	call := func(method, path, pass string) (*http.Response, []byte, error) {
		req, err := http.NewRequest(method, host+path, nil)
		if err != nil {
			return nil, nil, err
		}
		if pass != "" {
			req.SetBasicAuth(user, pass)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		return res, b, err
	}
	s := newConfiguredServer(t, root, binary, serverOptions{
		yamlConfig: true,
		configure: func(_ *server, c map[string]any) {
			c["app"] = map[string]any{"modules": []string{"api", "exec", "ffmpeg", "http", "mjpeg", "onvif", "rtmp", "rtsp", "srtp", "webrtc", "ws"}}
			c["srtp"] = map[string]string{"listen": fmt.Sprintf(":%d", allocatePorts(t, 1))}
			c["api"] = map[string]any{
				"listen": "", "unix_listen": socket, "local_auth": true,
				"username": user, "password": password,
				"allow_paths": []string{"/", "/api", "/api/frame.jpeg", "/api/preload", "/api/schemes", "/api/streams", "/api/webrtc", "/api/ws"},
			}
			c["exec"] = map[string]any{"allow_paths": []string{"ffmpeg"}}
			c["webrtc"] = map[string]any{
				"listen": fmt.Sprintf(":%d/tcp", webRTCFreePort(t)), "ice_servers": []string{},
				"filters": map[string]any{"loopback": true, "ips": []string{"127.0.0.1"}, "networks": []string{"udp4", "tcp4"}},
			}
			c["streams"] = map[string]any{"base": streamsConfig(c)["base"]}
			c["log"] = map[string]string{"format": "text", "level": "info"}
		},
		ready: func(s *server) bool {
			res, _, err := call("GET", "/api", password)
			return err == nil && res.StatusCode == 200 && tcpReady(s.rtsp)
		},
	})
	get := func(method, path, pass string, status int) (http.Header, []byte) {
		res, b, err := call(method, path, pass)
		must(t, err)
		require(t, res.StatusCode == status, "%s %s: HTTP %d, want %d: %s", method, path, res.StatusCode, status, b)
		return res.Header, b
	}
	path := func(endpoint string, pairs ...string) string {
		return strings.TrimPrefix((&server{http: host}).api(endpoint, pairs...), host)
	}
	preloaded := false
	defer func() {
		if preloaded {
			_, _, _ = call("DELETE", path("preload", "src", camera), password)
		}
	}()
	require(t, !tcpReady(s.http), "HA must not expose the HTTP listener")
	h, _ := get("GET", "/api", "", 401)
	require(t, strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic "), "missing Basic auth challenge")
	get("GET", "/api", "wrong", 401)
	get("GET", "/api/config", password, 404)
	get("POST", "/api/exit", password, 404)
	h, b := get("GET", "/api", password, 200)
	require(t, strings.HasPrefix(h.Get("Content-Type"), "application/json"), "HA cannot parse API response: %v", h)
	var app struct {
		Version string `json:"version"`
	}
	must(t, json.Unmarshal(b, &app))
	version, _, _ := strings.Cut(app.Version, "+")
	parts := strings.Split(version, ".")
	require(t, len(parts) == 3, "HA requires a semantic version: %s", b)
	major, err := strconv.Atoi(parts[0])
	must(t, err)
	minor, err := strconv.Atoi(parts[1])
	must(t, err)
	patch, err := strconv.Atoi(parts[2])
	must(t, err)
	require(t, major == 1 && (minor > 9 || minor == 9 && patch >= 13), "version not supported by go2rtc-client 0.4.0: %s", app.Version)
	log, err := os.ReadFile(s.proc.log)
	must(t, err)
	require(t, bytes.Contains(log, []byte("INF [api] listen addr=")), "HA startup marker missing: %s", log)
	_, b = get("GET", "/api/schemes", password, 200)
	var schemes []string
	must(t, json.Unmarshal(b, &schemes))
	for _, scheme := range []string{"rtsp", "ffmpeg", "http", "https"} {
		require(t, slices.Contains(schemes, scheme), "HA source scheme %q missing: %v", scheme, schemes)
	}

	// HA adds the camera and a self-referencing Opus transcode in one PUT.
	// Use the local RTSP source, including credentials, to check URL masking.
	source := strings.Replace(s.rtsp, "rtsp://", "rtsp://camera-user:camera-secret@", 1) + "/base"
	masked := strings.Replace(source, "camera-user:camera-secret@", "***@", 1)
	opus := "ffmpeg:" + camera + "#audio=opus#query=log_level=debug"
	add := path("streams", "name", camera, "src", source, "src", opus)
	get("PUT", add, "", 401)
	get("GET", path("streams", "src", camera), password, 404)
	get("PUT", add, password, 200)
	checkStreams := func(idle bool) {
		_, b := get("GET", "/api/streams", password, 200)
		// go2rtc-client 0.4.0 requires producers and a string url on every
		// producer. It accepts null producers as an empty list.
		var streams map[string]struct {
			Producers json.RawMessage `json:"producers"`
		}
		must(t, json.Unmarshal(b, &streams))
		var sources []string
		for name, stream := range streams {
			require(t, stream.Producers != nil, "missing producers for %s: %s", name, b)
			var producers []struct {
				URL *string `json:"url"`
			}
			must(t, json.Unmarshal(stream.Producers, &producers))
			for _, p := range producers {
				require(t, p.URL != nil, "missing producer URL for %s: %s", name, b)
				if name == camera {
					sources = append(sources, *p.URL)
				}
			}
		}
		require(t, slices.Contains(sources, masked), "HA cannot match the registered camera source: %v", sources)
		if idle {
			require(t, slices.Contains(sources, opus), "HA Opus source missing: %v", sources)
		}
		require(t, !bytes.Contains(b, []byte("camera-secret")), "unmasked camera credentials in streams response")
	}
	checkStreams(true)

	// Only the original RTSP producer must remain active under preload; the
	// Opus transcoder may stop when the WebRTC consumer disconnects.
	type producerState struct {
		URL       string   `json:"url"`
		ID        uint32   `json:"id"`
		BytesRecv uint64   `json:"bytes_recv"`
		Medias    []string `json:"medias"`
	}
	streamState := func() (producerState, int, int, error) {
		res, b, err := call("GET", path("streams", "src", camera), password)
		if err != nil {
			return producerState{}, 0, 0, err
		}
		if res.StatusCode != 200 {
			return producerState{}, 0, 0, fmt.Errorf("HTTP %d: %s", res.StatusCode, b)
		}
		var state struct {
			Producers []producerState   `json:"producers"`
			Consumers []json.RawMessage `json:"consumers"`
		}
		if err = json.Unmarshal(b, &state); err != nil {
			return producerState{}, 0, 0, err
		}
		var source producerState
		active := 0
		for _, p := range state.Producers {
			if len(p.Medias) != 0 {
				active++
			}
			if p.URL == masked {
				source = p
			}
		}
		return source, active, len(state.Consumers), nil
	}
	var pinned producerState
	get("PUT", path("preload", "src", camera), password, 200)
	preloaded = true
	_, b = get("GET", "/api/preload", password, 200)
	var preloads map[string]struct {
		Query *string `json:"query"`
	}
	must(t, json.Unmarshal(b, &preloads))
	require(t, preloads[camera].Query != nil, "HA cannot decode preload: %s", b)
	eventually(t, waitTimeout, "HA preload receiving media without a viewer", func() bool {
		source, _, consumers, err := streamState()
		if err != nil || consumers != 1 || source.ID == 0 || source.BytesRecv == 0 {
			return false
		}
		pinned = source
		return true
	})
	checkStreams(false)
	h, b = get("GET", path("frame.jpeg", "src", camera, "width", "80", "height", "60"), password, 200)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	must(t, err)
	require(t, h.Get("Content-Type") == "image/jpeg" && cfg.Width == 80 && cfg.Height == 60, "unexpected HA snapshot: %v %v", h, cfg)
	_, err = jpeg.Decode(bytes.NewReader(b))
	must(t, err)
	must(t, os.WriteFile(filepath.Join(s.dir, "ha-snapshot.jpg"), b, 0644))

	// The actual HA WebSocket envelope travels over the authenticated Unix
	// socket. Receive H.264 and Opus RTP, not just a successful SDP answer.
	address := "ws://localhost" + path("ws", "src", camera)
	get("GET", path("ws", "src", camera), "", 401)
	conn, err := compatibilityWS("unix", socket, address, host, nil)
	if conn != nil {
		_ = conn.Close()
	}
	require(t, errors.Is(err, websocket.ErrBadStatus), "unauthenticated HA WebSocket: %v", err)
	req, err := http.NewRequest("GET", host, nil)
	must(t, err)
	req.SetBasicAuth(user, password)
	conn, err = compatibilityWS("unix", socket, address, host, req.Header)
	must(t, err)
	defer conn.Close()
	pc := homeAssistantWebRTC(t, conn)
	defer pc.Close()
	checkStreams(false)
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, conn.Close())
	must(t, pc.Close())

	var after producerState
	eventually(t, waitTimeout, "HA preload holding the same producer after WebRTC disconnect", func() bool {
		source, _, consumers, err := streamState()
		if err != nil || consumers != 1 {
			return false
		}
		require(t, source.ID == pinned.ID, "HA preload restarted the producer: %d -> %d", pinned.ID, source.ID)
		after = source
		return true
	})
	eventually(t, waitTimeout, "HA preload still receiving media after WebRTC disconnect", func() bool {
		source, _, consumers, err := streamState()
		return err == nil && consumers == 1 && source.ID == pinned.ID && source.BytesRecv > after.BytesRecv
	})
	get("DELETE", path("preload", "src", camera), password, 200)
	preloaded = false
	_, b = get("GET", "/api/preload", password, 200)
	preloads = nil
	must(t, json.Unmarshal(b, &preloads))
	_, exists := preloads[camera]
	require(t, !exists, "HA preload was not removed: %s", b)
	eventually(t, waitTimeout, "HA preload producers stopped", func() bool {
		_, active, consumers, err := streamState()
		return err == nil && active == 0 && consumers == 0 && len(s.children(t)) == 0
	})
}

// Remove candidates from SDP so both peers must use the WebSocket signaling API.
func splitICECandidates(sdp string) (string, []string) {
	var lines, candidates []string
	for _, line := range strings.Split(sdp, "\n") {
		value := strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(value, "a=candidate:") {
			candidate := strings.TrimPrefix(value, "a=")
			if !slices.Contains(candidates, candidate) {
				candidates = append(candidates, candidate)
			}
		} else if value != "a=end-of-candidates" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n"), candidates
}

func homeAssistantWebRTC(t *scenario, conn *websocket.Conn) *pion.PeerConnection {
	// A full ICE peer may connect even when the server ignores trickled
	// candidates (peer-reflexive discovery). Do not give it any server
	// candidates until the server sends its first authenticated binding request.
	binding := make(chan struct{}, 1)
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	se.SetICEBindingRequestHandler(func(_ *stun.Message, _, _ ice.Candidate, _ *ice.CandidatePair) bool {
		select {
		case binding <- struct{}{}:
		default:
		}
		return false
	})
	pc, err := pion.NewAPI(pion.WithSettingEngine(se)).NewPeerConnection(pion.Configuration{})
	must(t, err)
	t.cleanup(func() { _ = pc.Close() })
	for _, kind := range []pion.RTPCodecType{pion.RTPCodecTypeVideo, pion.RTPCodecTypeAudio} {
		_, err := pc.AddTransceiverFromKind(kind, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly})
		must(t, err)
	}
	type receivedTrack struct {
		codec string
		err   error
	}
	received := make(chan receivedTrack, 4)
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		for i := 0; i < 10; i++ {
			packet, _, err := track.ReadRTP()
			if err != nil || len(packet.Payload) == 0 {
				received <- receivedTrack{err: fmt.Errorf("invalid RTP: %v", err)}
				return
			}
		}
		received <- receivedTrack{codec: strings.ToLower(track.Codec().MimeType)}
	})
	offer, localCandidates := splitICECandidates(webRTCOffer(t, pc))
	require(t, len(localCandidates) != 0, "no local ICE candidates")
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, compatibilityJSON.Send(conn, map[string]any{"type": "webrtc", "value": map[string]any{"type": "offer", "sdp": offer, "ice_servers": []any{}}}))
	for _, candidate := range localCandidates {
		must(t, compatibilityJSON.Send(conn, map[string]string{"type": "webrtc/candidate", "value": candidate}))
	}

	deadline := time.Now().Add(25 * time.Second)
	must(t, conn.SetReadDeadline(deadline))
	type message struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	messages := make(chan message)
	signalErr := make(chan error, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			var msg message
			if err := compatibilityJSON.Receive(conn, &msg); err != nil {
				signalErr <- err
				return
			}
			select {
			case messages <- msg:
			case <-done:
				return
			}
		}
	}()
	// Process signaling in one goroutine. Buffer server candidates until the
	// first inbound STUN check proves the server received a client candidate.
	var answered, checked, remoteReady, serverUDP bool
	var remoteCandidates []string
	got := map[string]bool{}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for !remoteReady || !got["video/h264"] || !got["audio/opus"] {
		select {
		case msg := <-messages:
			switch msg.Type {
			case "webrtc":
				require(t, !answered, "duplicate HA WebRTC answer")
				var answer pion.SessionDescription
				must(t, json.Unmarshal(msg.Value, &answer))
				require(t, answer.Type == pion.SDPTypeAnswer, "invalid HA WebRTC answer type: %v", answer.Type)
				answer.SDP, _ = splitICECandidates(answer.SDP)
				must(t, pc.SetRemoteDescription(answer))
				answered = true
			case "webrtc/candidate":
				var candidate string
				must(t, json.Unmarshal(msg.Value, &candidate))
				if candidate == "" {
					continue
				}
				fields := strings.Fields(candidate)
				require(t, len(fields) >= 8 && strings.HasPrefix(candidate, "candidate:"), "invalid HA ICE candidate: %q", candidate)
				if strings.EqualFold(fields[2], "udp") {
					serverUDP = true
				}
				if remoteReady {
					must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
				} else {
					remoteCandidates = append(remoteCandidates, candidate)
				}
			case "error":
				t.failf("HA WebRTC error: %s", msg.Value)
			}
		case <-binding:
			checked = true
		case tr := <-received:
			must(t, tr.err)
			got[tr.codec] = true
		case err := <-signalErr:
			must(t, err)
		case <-timer.C:
			t.failf("HA WebRTC: answer=%t inbound ICE check=%t server UDP candidate=%t media=%v", answered, checked, serverUDP, got)
		}
		if !remoteReady && answered && checked && serverUDP {
			for _, candidate := range remoteCandidates {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			}
			remoteReady = true
		}
	}
	return pc
}
