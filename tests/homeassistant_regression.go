package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	pion "github.com/pion/webrtc/v4"
	"golang.org/x/net/websocket"
)

// Use the same managed API transport as Home Assistant, including local auth.
type haRegressionClient struct {
	s      *server
	socket string
	client *http.Client
}

func newHARegression(t *scenario, root, binary string, ip string, configure func(*server, map[string]any)) *haRegressionClient {
	dir, err := os.MkdirTemp("", "go2rtc-ha-")
	must(t, err)
	t.cleanup(func() { _ = os.RemoveAll(dir) })
	ha := &haRegressionClient{socket: filepath.Join(dir, "api.sock")}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", ha.socket)
	}}
	t.cleanup(transport.CloseIdleConnections)
	ha.client = &http.Client{Transport: transport, Timeout: 15 * time.Second}
	ha.s = newConfiguredServer(t, root, binary, serverOptions{yamlConfig: true, configure: func(s *server, c map[string]any) {
		c["app"] = map[string]any{"modules": []string{"api", "exec", "ffmpeg", "http", "mjpeg", "onvif", "rtmp", "rtsp", "srtp", "webrtc", "ws"}}
		c["srtp"] = map[string]string{"listen": fmt.Sprintf(":%d", allocatePorts(t, 1))}
		c["api"] = map[string]any{"listen": "", "unix_listen": ha.socket, "local_auth": true, "username": "ha", "password": "secret", "allow_paths": []string{"/", "/api", "/api/frame.jpeg", "/api/preload", "/api/schemes", "/api/streams", "/api/webrtc", "/api/ws"}}
		c["exec"] = map[string]any{"allow_paths": []string{"ffmpeg"}}
		filters := map[string]any{"loopback": true, "networks": []string{"udp4", "tcp4"}}
		if ip != "" {
			filters["ips"] = []string{ip}
		}
		c["webrtc"] = map[string]any{"listen": fmt.Sprintf(":%d/tcp", webRTCFreePort(t)), "ice_servers": []any{}, "filters": filters}
		c["streams"] = map[string]any{"base": streamsConfig(c)["base"]}
		if configure != nil {
			configure(s, c)
		}
	}, ready: func(s *server) bool {
		status, _, err := ha.request("GET", "/api", time.Second)
		return err == nil && status == 200 && tcpReady(s.rtsp)
	}})
	return ha
}

func (h *haRegressionClient) path(endpoint string, pairs ...string) string {
	return (&server{}).api(endpoint, pairs...)
}
func (h *haRegressionClient) request(method, path string, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth("ha", "secret")
	res, err := h.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return res.StatusCode, b, err
}
func (h *haRegressionClient) get(t *scenario, method, path string) []byte {
	status, b, err := h.request(method, path, 15*time.Second)
	must(t, err)
	require(t, status == 200, "HA %s %s: %d %s", method, path, status, b)
	return b
}
func (h *haRegressionClient) info(name string) (streamInfo, error) {
	status, b, err := h.request("GET", h.path("streams", "src", name), 3*time.Second)
	var v streamInfo
	if err != nil {
		return v, err
	}
	if status != 200 {
		return v, fmt.Errorf("HTTP %d: %s", status, b)
	}
	err = json.Unmarshal(b, &v)
	return v, err
}
func (h *haRegressionClient) add(t *scenario, name, source string) {
	h.get(t, "PUT", h.path("streams", "name", name, "src", source, "src", "ffmpeg:"+name+"#audio=opus#query=log_level=debug"))
}
func (h *haRegressionClient) ws(t *scenario, name string) *websocket.Conn {
	req, err := http.NewRequest("GET", "http://localhost", nil)
	must(t, err)
	req.SetBasicAuth("ha", "secret")
	conn, err := compatibilityWS("unix", h.socket, "ws://localhost"+h.path("ws", "src", name), "http://localhost", req.Header)
	must(t, err)
	t.cleanup(func() { _ = conn.Close() })
	return conn
}

// Unlike the original Trickle ICE test, these clients send a complete offer,
// keep reading signaling and count RTP continuously for lifecycle assertions.
type compatibilityViewer struct {
	pc           *pion.PeerConnection
	conn         *websocket.Conn
	video, audio atomic.Uint64
	unexpected   atomic.Bool
}

func newCompatibilityViewer(t *scenario, conn *websocket.Conn, ip string, servers []pion.ICEServer, audio bool) *compatibilityViewer {
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	se.SetIPFilter(func(v net.IP) bool { return v.Equal(net.ParseIP(ip)) })
	pc, err := pion.NewAPI(pion.WithSettingEngine(se)).NewPeerConnection(pion.Configuration{})
	must(t, err)
	v := &compatibilityViewer{pc: pc, conn: conn}
	t.cleanup(v.close)
	webRTCAddVideo(t, pc)
	// HA offers audio even for video-only cameras.
	_, err = pc.AddTransceiverFromKind(pion.RTPCodecTypeAudio, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly})
	must(t, err)
	pc.OnTrack(func(tr *pion.TrackRemote, _ *pion.RTPReceiver) {
		codec := strings.ToLower(tr.Codec().MimeType)
		if codec != "video/h264" && (codec != "audio/opus" || !audio) {
			v.unexpected.Store(true)
		}
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			if len(p.Payload) == 0 {
				continue
			}
			switch codec {
			case "video/h264":
				if p.Marker {
					v.video.Add(1)
				}
			case "audio/opus":
				v.audio.Add(1)
			}
		}
	})
	offer := webRTCOffer(t, pc)
	if servers == nil {
		servers = []pion.ICEServer{}
	}
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, compatibilityJSON.Send(conn, map[string]any{"type": "webrtc", "value": map[string]any{"type": "offer", "sdp": offer, "ice_servers": servers}}))
	must(t, conn.SetReadDeadline(time.Now().Add(waitTimeout)))
	var pending []string
	answered := false
	for !answered || len(pending) == 0 {
		var msg struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		}
		must(t, compatibilityJSON.Receive(conn, &msg))
		switch msg.Type {
		case "webrtc":
			var answer pion.SessionDescription
			must(t, json.Unmarshal(msg.Value, &answer))
			require(t, !answered && answer.Type == pion.SDPTypeAnswer, "unexpected HA answer")
			must(t, pc.SetRemoteDescription(answer))
			answered = true
			for _, candidate := range pending {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			}
		case "webrtc/candidate":
			var candidate string
			must(t, json.Unmarshal(msg.Value, &candidate))
			if candidate == "" {
				continue
			}
			pending = append(pending, candidate)
			if answered {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			}
		case "error":
			t.failf("HA signaling error: %s", msg.Value)
		}
	}
	must(t, conn.SetReadDeadline(time.Time{}))
	go func() {
		for {
			var msg struct {
				Type  string          `json:"type"`
				Value json.RawMessage `json:"value"`
			}
			if compatibilityJSON.Receive(conn, &msg) != nil {
				return
			}
			if msg.Type == "webrtc/candidate" {
				var c string
				if json.Unmarshal(msg.Value, &c) != nil || pc.AddICECandidate(pion.ICECandidateInit{Candidate: c}) != nil {
					v.unexpected.Store(true)
					return
				}
			} else if msg.Type == "error" {
				v.unexpected.Store(true)
				return
			}
		}
	}()
	return v
}
func (v *compatibilityViewer) close() {
	_ = v.conn.SetWriteDeadline(time.Now().Add(time.Second))
	_ = v.conn.Close()
	_ = v.pc.Close()
}
func (v *compatibilityViewer) flowing(t *scenario, audio bool, timeout time.Duration) {
	beforeV, beforeA := v.video.Load(), v.audio.Load()
	eventually(t, timeout, "HA live RTP", func() bool {
		return !v.unexpected.Load() && v.video.Load() >= beforeV+5 && (!audio || v.audio.Load() >= beforeA+10)
	})
	if !audio {
		require(t, v.audio.Load() == 0, "video-only camera acquired an audio track")
	}
}

func homeAssistantVideoOnly(t *scenario, root, binary string) {
	ha := newHARegression(t, root, binary, "127.0.0.1", func(_ *server, c map[string]any) { streamsConfig(c)["base"] = "ffmpeg:fixture.mp4#video=copy" })
	ha.add(t, "camera", ha.s.rtsp+"/base")
	for i := 0; i < 2; i++ {
		v := newCompatibilityViewer(t, ha.ws(t, "camera"), "127.0.0.1", nil, false)
		v.flowing(t, false, waitTimeout)
		var pid string
		eventually(t, waitTimeout, "video-only camera without an audio transcoder", func() bool {
			children := ha.s.children(t)
			if len(children) != 1 {
				return false
			}
			pid = strings.Fields(children[0])[0]
			return true
		})
		v.flowing(t, false, waitTimeout)
		children := ha.s.children(t)
		require(t, len(children) == 1 && strings.Fields(children[0])[0] == pid, "video-only FFmpeg restarted or extra child appeared: original PID %s, children %v", pid, children)
		v.close()
		eventually(t, waitTimeout, "video-only camera disconnected", func() bool {
			v, err := ha.info("camera")
			return err == nil && len(v.Consumers) == 0 && activeProducers(v) == 0 && len(ha.s.children(t)) == 0
		})
	}
}

func homeAssistantGenericCamera(t *scenario, root, binary string) {
	ha := newHARegression(t, root, binary, "127.0.0.1", nil)
	ha.add(t, "camera", "ffmpeg:"+ha.s.rtsp+"/base")
	v := newCompatibilityViewer(t, ha.ws(t, "camera"), "127.0.0.1", nil, true)
	defer v.close()
	v.flowing(t, true, waitTimeout)
	v.flowing(t, true, waitTimeout)
}

func homeAssistantConcurrentViewers(t *scenario, root, binary string) {
	ha := newHARegression(t, root, binary, "127.0.0.1", nil)
	source := strings.Replace(ha.s.rtsp, "rtsp://", "rtsp://camera-user:camera-secret@", 1) + "/base"
	masked := strings.Replace(source, "camera-user:camera-secret@", "***@", 1)
	ha.add(t, "camera", source)
	var viewers []*compatibilityViewer
	for i := 0; i < 3; i++ {
		// HA lists sources before opening each viewer and recognizes its
		// previously registered source even when userinfo is masked.
		b := ha.get(t, "GET", "/api/streams")
		var streams map[string]struct {
			Producers []struct {
				URL string `json:"url"`
			} `json:"producers"`
		}
		must(t, json.Unmarshal(b, &streams))
		matched := false
		for _, p := range streams["camera"].Producers {
			matched = matched || p.URL == masked
		}
		require(t, matched && !strings.Contains(string(b), "camera-secret"), "HA source identity changed: %s", b)
		v := newCompatibilityViewer(t, ha.ws(t, "camera"), "127.0.0.1", nil, true)
		viewers = append(viewers, v)
		v.flowing(t, true, waitTimeout)
		base, err := ha.info("base")
		must(t, err)
		require(t, len(base.Consumers) == 1 && activeProducers(base) == 1, "multiple upstream RTSP connections: %+v", base)
	}
	for i, v := range viewers {
		v.close()
		eventually(t, waitTimeout, "HA viewer removal", func() bool {
			info, err := ha.info("camera")
			if err != nil {
				return false
			}
			var count int
			for _, raw := range info.Consumers {
				var consumer struct {
					Format string `json:"format_name"`
				}
				if json.Unmarshal(raw, &consumer) != nil {
					return false
				}
				if consumer.Format == "webrtc" {
					count++
				}
			}
			return count == len(viewers)-i-1
		})
		for _, remaining := range viewers[i+1:] {
			remaining.flowing(t, true, waitTimeout)
		}
	}
	eventually(t, waitTimeout, "all HA viewers and upstream resources released", func() bool {
		camera, err := ha.info("camera")
		base, baseErr := ha.info("base")
		return err == nil && baseErr == nil && len(camera.Consumers) == 0 && activeProducers(camera) == 0 && len(base.Consumers) == 0 && activeProducers(base) == 0 && len(ha.s.children(t)) == 0
	})
}

func homeAssistantConcurrentPreload(t *scenario, root, binary string) {
	cam := newCompatibilityCamera(t, root)
	ha := newHARegression(t, root, binary, "127.0.0.1", nil)
	for _, name := range []string{"slow", "fast1", "fast2"} {
		ha.add(t, name, cam.url(name)+"#backchannel=0")
	}
	type result struct {
		status int
		body   []byte
		err    error
	}
	put := func(name string, timeout time.Duration) result {
		status, b, err := ha.request("PUT", ha.path("preload", "src", name), timeout)
		return result{status, b, err}
	}
	slow := make(chan result, 1)
	go func() { slow <- put("slow", 15*time.Second) }()
	released := false
	defer func() {
		if !released {
			close(cam.stall)
		}
	}()
	select {
	case <-cam.stalled:
	case <-time.After(waitTimeout):
		t.failf("slow camera never reached DESCRIBE")
	}
	// The blocked DESCRIBE is intentionally not released until both unrelated
	// preload operations finish. A global lock held across I/O fails here.
	read := make(chan result, 1)
	go func() {
		status, b, err := ha.request("GET", "/api/preload", 3*time.Second)
		read <- result{status, b, err}
	}()
	fast := make(chan result, 2)
	for _, name := range []string{"fast1", "fast2"} {
		go func(name string) { fast <- put(name, 4*time.Second) }(name)
	}
	r := <-read
	must(t, r.err)
	require(t, r.status == 200, "preload list blocked: %d %s", r.status, r.body)
	for range 2 {
		r = <-fast
		must(t, r.err)
		require(t, r.status == 200, "unrelated preload blocked: %d %s", r.status, r.body)
	}
	close(cam.stall)
	released = true
	r = <-slow
	must(t, r.err)
	require(t, r.status == 200, "slow preload failed: %d %s", r.status, r.body)
	for _, name := range []string{"slow", "fast1", "fast2"} {
		eventually(t, waitTimeout, "preloaded "+name, func() bool { _, video, _, frames := cam.state(name); return video == 1 && frames >= 5 })
		ha.get(t, "DELETE", ha.path("preload", "src", name))
	}
}

func homeAssistantICE(t *scenario, root, binary string) {
	ip := nonLoopbackIP(t)
	fixture := newICEFixture(t)
	// No explicit IP filter on the server: exercise the default that previously
	// caused STUN/TURN socket fan-out on multi-interface systems.
	ha := newHARegression(t, root, binary, "", nil)
	ha.add(t, "camera", ha.s.rtsp+"/base")
	start := time.Now()
	v := newCompatibilityViewer(t, ha.ws(t, "camera"), ip, fixture.servers, true)
	defer v.close()
	eventually(t, 8*time.Second, "HA non-loopback ICE connected", func() bool {
		return v.pc.ICEConnectionState() == pion.ICEConnectionStateConnected || v.pc.ICEConnectionState() == pion.ICEConnectionStateCompleted
	})
	require(t, time.Since(start) < 10*time.Second, "ICE connectivity checks took %s", time.Since(start))
	pair, err := v.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	must(t, err)
	require(t, pair != nil && pair.Local.Address == ip, "HA selected wrong local interface: %v", pair)
	v.flowing(t, true, waitTimeout)
	eventually(t, waitTimeout, "local STUN and TURN gathering", func() bool { return fixture.stunSockets.Load() > 0 && fixture.turnDials.Load() > 0 })
	fixture.check(t, ha.s, 1)
}
