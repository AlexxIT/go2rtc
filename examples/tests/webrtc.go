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

	"github.com/gorilla/websocket"
	"github.com/pion/stun/v4"
	"github.com/pion/turn/v5"
	pion "github.com/pion/webrtc/v4"
)

const testMappedIP = "127.0.0.2" // Keep even connectivity checks on loopback.

// A deterministic STUN mapping and a real, authenticated TCP TURN server.
// Only go2rtc receives these URLs, so the counters measure its gathering alone.
type iceFixture struct {
	servers     []pion.ICEServer
	stunSockets atomic.Int32
	turnDials   atomic.Int32
}

type countingListener struct {
	net.Listener
	count *atomic.Int32
}

func (l *countingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.count.Add(1)
	}
	return c, err
}

func newICEFixture(t *scenario) *iceFixture {
	f := new(iceFixture)
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	t.cleanup(func() { _ = udp.Close() })
	go func() {
		buf := make([]byte, 1500)
		seen := make(map[string]bool)
		for {
			n, addr, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			req := stun.Message{Raw: buf[:n]}
			if req.Decode() != nil || req.Type != stun.BindingRequest {
				continue
			}
			// Retransmissions from the same socket are not fan-out.
			if key := addr.String(); !seen[key] {
				seen[key] = true
				f.stunSockets.Add(1)
			}
			res, err := stun.Build(&req, stun.BindingSuccess, &stun.XORMappedAddress{
				IP: net.ParseIP(testMappedIP), Port: addr.Port,
			})
			if err == nil {
				_, _ = udp.WriteToUDP(res.Raw, addr)
			}
		}
	}()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.cleanup(func() { _ = ln.Close() })
	const realm, user, pass = "go2rtc-test", "test", "secret"
	key := turn.GenerateAuthKey(user, realm, pass)
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(ra *turn.RequestAttributes) (string, []byte, bool) {
			return user, key, ra.Username == user
		},
		ListenerConfigs: []turn.ListenerConfig{{
			Listener: &countingListener{Listener: ln, count: &f.turnDials},
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1",
			},
		}},
	})
	must(t, err)
	t.cleanup(func() { _ = server.Close() })
	f.servers = []pion.ICEServer{
		{URLs: []string{"stun:" + udp.LocalAddr().String()}},
		{URLs: []string{"turn:" + ln.Addr().String() + "?transport=tcp"}, Username: user, Credential: pass},
	}
	return f
}

func (f *iceFixture) check(t *scenario, s *server, want int32) {
	stun, turn := f.stunSockets.Load(), f.turnDials.Load()
	must(t, os.WriteFile(filepath.Join(s.dir, "ice-counts.txt"), []byte(fmt.Sprintf("STUN source sockets: %d\nTURN TCP connections: %d\n", stun, turn)), 0600))
	require(t, stun == want, "expected %d STUN source sockets, got %d", want, stun)
	require(t, turn == want, "expected %d TURN TCP connections, got %d", want, turn)
}

func newWebRTCServer(t *scenario, root, binary string, servers []pion.ICEServer, explicitIP bool, listen string) *server {
	filters := map[string]any{"loopback": true, "networks": []string{"udp4", "tcp4"}}
	if explicitIP {
		filters["ips"] = []string{"127.0.0.1"}
	}
	return newWebRTCConfiguredServer(t, root, binary, servers, listen, filters, nil)
}

func newWebRTCConfiguredServer(t *scenario, root, binary string, servers []pion.ICEServer, listen string, filters map[string]any, configure func(*server, map[string]any)) *server {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		app := c["app"].(map[string]any)
		app["modules"] = append(app["modules"].([]string), "webrtc")
		// Use only local ICE servers, with or without the normal server mux.
		iceServers := make([]map[string]any, 0, len(servers))
		for _, server := range servers {
			iceServers = append(iceServers, map[string]any{
				"urls": server.URLs, "username": server.Username, "credential": server.Credential,
			})
		}
		c["webrtc"] = map[string]any{"listen": listen, "filters": filters, "ice_servers": iceServers}
		if configure != nil {
			configure(s, c)
		}
	}})
	eventually(t, waitTimeout, "WebRTC API", func() bool {
		status, _, _, err := request("OPTIONS", s.api("webrtc"), time.Second)
		return err == nil && status == http.StatusNoContent
	})
	return s
}

func webRTCNewPeer(t *scenario, config pion.Configuration) *pion.PeerConnection {
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	se.SetIPFilter(func(ip net.IP) bool { return ip.Equal(net.IPv4(127, 0, 0, 1)) })
	pc, err := pion.NewAPI(pion.WithSettingEngine(se)).NewPeerConnection(config)
	must(t, err)
	t.cleanup(func() { _ = pc.Close() })
	return pc
}

func webRTCPeer(t *scenario, direction pion.RTPTransceiverDirection) *pion.PeerConnection {
	pc := webRTCNewPeer(t, pion.Configuration{})
	_, err := pc.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{Direction: direction})
	must(t, err)
	return pc
}

func webRTCOffer(t *scenario, pc *pion.PeerConnection) string {
	done := pion.GatheringCompletePromise(pc)
	offer, err := pc.CreateOffer(nil)
	must(t, err)
	must(t, pc.SetLocalDescription(offer))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.failf("client ICE gathering timed out")
	}
	return pc.LocalDescription().SDP
}

// Deduplicate candidates: a candidate may be present both in the SDP and
// in trickle ICE messages (or twice in a complete answer).
type iceCandidates map[string]bool

func (c iceCandidates) add(s string) {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "a="))
		if strings.HasPrefix(line, "candidate:") {
			c[line] = true
		}
	}
}

func (c iceCandidates) ready() bool {
	var host, srflx, relay bool
	for candidate := range c {
		fields := strings.Fields(candidate)
		if len(fields) >= 8 {
			host = host || fields[7] == "host" && fields[4] == "127.0.0.1"
			srflx = srflx || fields[7] == "srflx"
			relay = relay || fields[7] == "relay"
		}
	}
	return host && srflx && relay
}

func (c iceCandidates) check(t *scenario, hostIP string) (srflx, relay int) {
	host := false
	_, docker, _ := net.ParseCIDR("172.16.0.0/12")
	for candidate := range c {
		fields := strings.Fields(candidate)
		require(t, len(fields) >= 8 && fields[6] == "typ", "invalid ICE candidate: %s", candidate)
		switch fields[7] {
		case "host":
			require(t, !docker.Contains(net.ParseIP(fields[4])), "Docker host candidate leaked: %s", candidate)
			if hostIP != "" {
				require(t, fields[4] == hostIP, "unexpected host candidate: %s", candidate)
			}
			host = host || fields[4] == "127.0.0.1"
		case "srflx":
			srflx++
			require(t, fields[4] == testMappedIP, "unexpected STUN address: %s", candidate)
			// Pion ICE v4.4.10 hides related addresses by default.
			require(t, len(fields) >= 12 && fields[8] == "raddr" && fields[9] == "0.0.0.0" &&
				fields[10] == "rport" && fields[11] == "9", "unexpected related address: %s", candidate)
		case "relay":
			require(t, fields[4] == "127.0.0.1", "unexpected TURN relay: %s", candidate)
			relay++
		}
	}
	require(t, host, "missing loopback host candidate")
	return
}

func webRTCWHIP(t *scenario, s *server, pc *pion.PeerConnection) string {
	offer := webRTCOffer(t, pc)
	must(t, os.WriteFile(filepath.Join(s.dir, "offer.sdp"), []byte(offer), 0600))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	address := s.api("webrtc", "dst", "rtsp_push")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(offer))
	must(t, err)
	req.Header.Set("Content-Type", "application/sdp")
	res, err := localHTTPClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	must(t, err)
	require(t, res.StatusCode == http.StatusCreated, "WHIP HTTP %d: %s", res.StatusCode, b)
	location, err := req.URL.Parse(res.Header.Get("Location"))
	must(t, err)
	require(t, location.Query().Get("id") != "", "missing WHIP session Location")
	t.cleanup(func() {
		status, _, b, err := request("DELETE", location.String(), 5*time.Second)
		must(t, err)
		require(t, status == http.StatusOK, "WHIP DELETE HTTP %d: %s", status, b)
	})
	must(t, os.WriteFile(filepath.Join(s.dir, "answer.sdp"), b, 0600))
	return string(b)
}

func webRTCGather(t *scenario, root, binary string, explicitIP bool) {
	f := newICEFixture(t)
	s := newWebRTCServer(t, root, binary, f.servers, explicitIP, "")
	pc := webRTCPeer(t, pion.RTPTransceiverDirectionSendonly)
	candidates := iceCandidates{}
	candidates.add(webRTCWHIP(t, s, pc))
	hostIP := ""
	if explicitIP {
		hostIP = "127.0.0.1"
	}
	// WHIP returns only after ICE gathering completes, so these assertions
	// cannot miss sockets created late in the gathering process.
	f.check(t, s, 1)
	srflx, relay := candidates.check(t, hostIP)
	require(t, srflx == 1 && relay == 1, "expected one srflx and one relay, got %d and %d", srflx, relay)
}

func webRTCHomeAssistant(t *scenario, root, binary string) {
	webRTCWSWithICE(t, root, binary, "offer")
}

func webRTCWSWithICE(t *scenario, root, binary, mode string) {
	f := newICEFixture(t)
	servers := f.servers
	if mode == "offer" {
		// HA supplies ICE servers in the offer instead of go2rtc.yaml.
		servers = nil
	}
	s := newWebRTCServer(t, root, binary, servers, false, fmt.Sprintf("127.0.0.1:%d", webRTCFreePort(t)))
	pc := webRTCPeer(t, pion.RTPTransceiverDirectionRecvonly)
	rtp := make(chan error, 1)
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		if !strings.EqualFold(track.Codec().MimeType, pion.MimeTypeH264) {
			rtp <- fmt.Errorf("unexpected video codec: %s", track.Codec().MimeType)
			return
		}
		for i := 0; i < 10; i++ {
			packet, _, err := track.ReadRTP()
			if err != nil || len(packet.Payload) == 0 {
				rtp <- fmt.Errorf("invalid RTP packet: %v", err)
				return
			}
		}
		rtp <- nil
	})
	offer := webRTCOffer(t, pc)
	must(t, os.WriteFile(filepath.Join(s.dir, "offer.sdp"), []byte(offer), 0600))
	address := "ws" + strings.TrimPrefix(s.api("ws", "src", "base"), "http")
	// Disable HTTP_PROXY and use a bounded handshake.
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(address, nil)
	must(t, err)
	defer conn.Close()
	defer pc.Close()
	value := map[string]any{"type": "offer", "sdp": offer}
	switch mode {
	case "offer":
		value["ice_servers"] = f.servers
	case "empty":
		value["ice_servers"] = []pion.ICEServer{}
	}
	must(t, conn.WriteJSON(map[string]any{"type": "webrtc", "value": value}))

	type message struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	deadline := time.Now().Add(15 * time.Second)
	must(t, conn.SetReadDeadline(deadline))
	log, err := os.Create(filepath.Join(s.dir, "signaling.jsonl"))
	must(t, err)
	defer log.Close()
	candidates := iceCandidates{}
	answered := false
	ready := func() bool {
		if mode != "empty" {
			return candidates.ready()
		}
		for candidate := range candidates {
			f := strings.Fields(candidate)
			if len(f) >= 8 && f[7] == "host" && f[4] == "127.0.0.1" {
				return true
			}
		}
		return false
	}
	for !answered || !ready() {
		var m message
		must(t, conn.ReadJSON(&m))
		must(t, json.NewEncoder(log).Encode(m))
		switch m.Type {
		case "error":
			t.failf("WebRTC offer: %s", m.Value)
		case "webrtc":
			var answer pion.SessionDescription
			must(t, json.Unmarshal(m.Value, &answer))
			must(t, os.WriteFile(filepath.Join(s.dir, "answer.sdp"), []byte(answer.SDP), 0600))
			must(t, pc.SetRemoteDescription(answer))
			candidates.add(answer.SDP)
			answered = true
		case "webrtc/candidate":
			var candidate string
			must(t, json.Unmarshal(m.Value, &candidate))
			must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			candidates.add(candidate)
		}
	}
	select {
	case err := <-rtp:
		must(t, err)
	case <-time.After(time.Until(deadline)):
		t.failf("no WebRTC video with TURN enabled")
	}
	want := 1
	if mode == "empty" {
		want = 0
	}
	f.check(t, s, int32(want))
	srflx, relay := candidates.check(t, "")
	require(t, srflx == want && relay == want, "unexpected ICE fan-out: %d srflx, %d relay (want %d each)", srflx, relay, want)
	pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	must(t, err)
	require(t, pair != nil && pair.Remote.Typ == pion.ICECandidateTypeHost, "expected direct host candidate pair, got %v", pair)
}
