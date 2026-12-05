package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func webRTCLiveScenarios(root, binary string) []testCase {
	return []testCase{
		{"WebRTCBackchannel", func(t *scenario) { webRTCTalk(t, root, binary, false) }},
		{"WebRTCRenegotiation", func(t *scenario) { webRTCTalk(t, root, binary, true) }},
		{"WebRTCICETCP", func(t *scenario) { webRTCICETCP(t, root, binary) }},
		{"WebRTCNACK", func(t *scenario) { webRTCNACK(t, root, binary) }},
		{"WebRTCPLI", func(t *scenario) { webRTCPLI(t, root, binary) }},
		{"WebRTCConcurrentClients", func(t *scenario) { webRTCConcurrent(t, root, binary) }},
	}
}

// Track callbacks never call scenario assertions or block the RTP reader.
// A video count represents completed RTP frames, rather than fragments.
type webRTCCounts struct {
	video, audio, videoTracks atomic.Uint64
	videoSSRC                 atomic.Uint32
}

func watchWebRTC(pc *pion.PeerConnection) *webRTCCounts {
	c := new(webRTCCounts)
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		video := strings.EqualFold(track.Codec().MimeType, pion.MimeTypeH264)
		audio := strings.EqualFold(track.Codec().MimeType, pion.MimeTypePCMA)
		if video {
			c.videoTracks.Add(1)
			c.videoSSRC.Store(uint32(track.SSRC()))
		}
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if len(pkt.Payload) == 0 {
				continue
			}
			if video && pkt.Marker {
				c.video.Add(1)
			}
			if audio {
				c.audio.Add(1)
			}
		}
	})
	return c
}

func webRTCAddVideo(t *scenario, pc *pion.PeerConnection) {
	_, err := pc.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly})
	must(t, err)
}

func webRTCPCMA(t *scenario, tr *pion.RTPTransceiver) {
	must(t, tr.SetCodecPreferences([]pion.RTPCodecParameters{{
		RTPCodecCapability: pion.RTPCodecCapability{MimeType: pion.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8,
	}}))
}

func webRTCAddAudio(t *scenario, pc *pion.PeerConnection) *pion.RTPTransceiver {
	tr, err := pc.AddTransceiverFromKind(pion.RTPCodecTypeAudio, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly})
	must(t, err)
	webRTCPCMA(t, tr)
	return tr
}

// Full local ICE offer, trickle answer. Keep the same WebSocket for reoffers.
// A reoffer without ICE restart must not wait for a new gathering cycle.
func webRTCWSExchange(t *scenario, s *server, pc *pion.PeerConnection, conn *websocket.Conn, initial bool) {
	var offer string
	label := "initial"
	if initial {
		offer = webRTCOffer(t, pc)
	} else {
		label = "renegotiation"
		desc, err := pc.CreateOffer(nil)
		must(t, err)
		must(t, pc.SetLocalDescription(desc))
		offer = pc.LocalDescription().SDP
	}
	must(t, os.WriteFile(filepath.Join(s.dir, label+"-offer.sdp"), []byte(offer), 0600))
	deadline := time.Now().Add(waitTimeout)
	must(t, conn.SetWriteDeadline(deadline))
	must(t, conn.SetReadDeadline(deadline))
	must(t, conn.WriteJSON(map[string]any{"type": "webrtc", "value": map[string]any{"type": "offer", "sdp": offer}}))
	var pending []string
	answered, host := false, false
	for !answered || (initial && !host) {
		var msg struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		}
		must(t, conn.ReadJSON(&msg))
		switch msg.Type {
		case "error":
			t.failf("WebRTC %s: %s", label, msg.Value)
		case "webrtc":
			var answer pion.SessionDescription
			must(t, json.Unmarshal(msg.Value, &answer))
			must(t, os.WriteFile(filepath.Join(s.dir, label+"-answer.sdp"), []byte(answer.SDP), 0600))
			must(t, pc.SetRemoteDescription(answer))
			answered = true
			candidates := iceCandidates{}
			candidates.add(answer.SDP)
			for candidate := range candidates {
				host = host || webRTCLoopbackCandidate(candidate)
			}
			for _, candidate := range pending {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			}
			pending = nil
		case "webrtc/candidate":
			var candidate string
			must(t, json.Unmarshal(msg.Value, &candidate))
			host = host || webRTCLoopbackCandidate(candidate)
			if answered {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: candidate}))
			} else {
				pending = append(pending, candidate)
			}
		}
	}
}

func webRTCLoopbackCandidate(candidate string) bool {
	f := strings.Fields(candidate)
	return len(f) >= 8 && f[4] == "127.0.0.1" && f[7] == "host"
}

func webRTCTalk(t *scenario, root, binary string, renegotiate bool) {
	const blocks = 50
	var folder string
	s := newWebRTCConfiguredServer(t, root, binary, nil, "", map[string]any{
		"loopback": true, "networks": []string{"udp4"}, "ips": []string{"127.0.0.1"},
	}, func(s *server, c map[string]any) {
		folder = filepath.Join(s.dir, "microphone")
		streamsConfig(c)["base"] = []string{
			"ffmpeg:fixture.mp4#video=copy#audio=pcma",
			helperSource(t, "sink", folder, "backchannel=1#format=pcm#audio=alaw/8000#timeout=5", strconv.Itoa(blocks*160)),
		}
	})
	// Use a tone different from the camera's 997 Hz. Repeat a 20 ms block,
	// so the raw sink can verify every byte even if initial packets are lost.
	payload := ffmpeg(t, s.dir, "microphone-tone", "-f", "lavfi", "-i", "sine=frequency=1500:sample_rate=8000", "-t", "0.02", "-c:a", "pcm_alaw", "-f", "alaw", "-")
	require(t, len(payload) == 160, "unexpected microphone block: %d bytes", len(payload))
	pc := webRTCNewPeer(t, pion.Configuration{})
	defer pc.Close()
	webRTCAddVideo(t, pc)
	counts := watchWebRTC(pc)
	mic, err := pion.NewTrackLocalStaticSample(pion.RTPCodecCapability{MimeType: pion.MimeTypePCMA, ClockRate: 8000}, "mic", "browser")
	must(t, err)
	var sender *pion.RTPSender
	if renegotiate {
		webRTCAddAudio(t, pc)
	} else {
		tr, err := pc.AddTransceiverFromTrack(mic, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionSendrecv})
		must(t, err)
		webRTCPCMA(t, tr)
		sender = tr.Sender()
	}
	address := "ws" + strings.TrimPrefix(s.api("ws", "src", "base"), "http")
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(address, nil)
	must(t, err)
	defer conn.Close()
	webRTCWSExchange(t, s, pc, conn, true)
	eventually(t, waitTimeout, "initial camera audio and video", func() bool {
		return counts.video.Load() >= 5 && counts.audio.Load() >= 10
	})
	beforeVideo, beforeAudio := counts.video.Load(), counts.audio.Load()
	ssrc := counts.videoSSRC.Load()
	if renegotiate {
		// The initial recvonly audio transceiver must be reused by AddTrack.
		// No second connection and no second video sender should be created.
		before := s.children(t)
		require(t, len(before) == 1, "expected one running camera source, got %v", before)
		pid := strings.Fields(before[0])[0]
		sender, err = pc.AddTrack(mic)
		must(t, err)
		require(t, len(pc.GetTransceivers()) == 2, "microphone did not reuse the audio transceiver")
		webRTCWSExchange(t, s, pc, conn, false)
		info, err := s.info("base")
		must(t, err)
		require(t, len(info.Consumers) == 1, "renegotiation created %d consumers", len(info.Consumers))
		found := false
		for _, child := range s.children(t) {
			found = found || strings.Fields(child)[0] == pid
		}
		require(t, found, "renegotiation restarted the camera source")
	}
	// Drain RTCP for the browser's audio sender.
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	path := filepath.Join(folder, "received.bin")
	deadline := time.Now().Add(8 * time.Second)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		require(t, time.Now().Before(deadline), "microphone audio did not reach backchannel")
		<-ticker.C
		must(t, mic.WriteSample(media.Sample{Data: payload, Duration: 20 * time.Millisecond}))
	}
	got, err := os.ReadFile(path)
	must(t, err)
	require(t, bytes.Equal(got, bytes.Repeat(payload, blocks)), "microphone PCM mismatch: %d bytes", len(got))
	require(t, counts.video.Load() > beforeVideo && counts.audio.Load() > beforeAudio, "camera media stopped during backchannel")
	require(t, counts.videoTracks.Load() == 1 && counts.videoSSRC.Load() == ssrc, "video track or SSRC changed")
	require(t, pc.ConnectionState() == pion.PeerConnectionStateConnected, "WebRTC disconnected during backchannel")
}

func webRTCICETCP(t *scenario, root, binary string) {
	port := webRTCFreePort(t)
	s := newWebRTCConfiguredServer(t, root, binary, nil, fmt.Sprintf("127.0.0.1:%d/tcp", port), map[string]any{
		"loopback": true, "networks": []string{"tcp4"}, "ips": []string{"127.0.0.1"},
	}, nil)
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeTCP4})
	se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	pc, err := pion.NewAPI(pion.WithSettingEngine(se)).NewPeerConnection(pion.Configuration{})
	must(t, err)
	defer pc.Close()
	webRTCAddVideo(t, pc)
	counts := watchWebRTC(pc)
	webRTCWHEP(t, s, pc)
	eventually(t, waitTimeout, "video over ICE-TCP", func() bool { return counts.video.Load() >= 10 })
	pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	must(t, err)
	require(t, pair != nil && pair.Local.Protocol == pion.ICEProtocolTCP && pair.Remote.Protocol == pion.ICEProtocolTCP && int(pair.Remote.Port) == port, "wrong ICE-TCP candidate pair: %v", pair)
}

// The SRTP header remains visible on the wire. Drop exactly one RTP datagram
// before it reaches ICE/SRTP, not after delivery to the application. Leave
// STUN, DTLS and SRTCP alone. The peer's default NACK generator must repair it.
type webRTCLostPacket struct {
	seq       uint16
	timestamp uint32
	ssrc      uint32
}

type webRTCLossConn struct {
	net.PacketConn
	armed atomic.Bool
	lost  chan webRTCLostPacket
}

func (c *webRTCLossConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(b)
		if err != nil {
			return n, addr, err
		}
		// RFC 7983: RTP/RTCP first byte 128..191; RTCP packet types
		// 192..223 in the second byte. H.264 uses a dynamic RTP PT.
		if n >= 12 && b[0]&0xc0 == 0x80 && (b[1] < 192 || b[1] > 223) && b[1]&0x7f >= 96 && c.armed.CompareAndSwap(true, false) {
			c.lost <- webRTCLostPacket{binary.BigEndian.Uint16(b[2:4]), binary.BigEndian.Uint32(b[4:8]), binary.BigEndian.Uint32(b[8:12])}
			continue
		}
		return n, addr, nil
	}
}

func webRTCNACK(t *scenario, root, binary string) {
	s := newWebRTCServer(t, root, binary, nil, true, fmt.Sprintf("127.0.0.1:%d/udp", webRTCFreePort(t)))
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer udp.Close()
	loss := &webRTCLossConn{PacketConn: udp, lost: make(chan webRTCLostPacket, 1)}
	mux := pion.NewICEUDPMux(nil, loss)
	defer mux.Close()
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	se.SetICEUDPMux(mux)
	pc, err := pion.NewAPI(pion.WithSettingEngine(se)).NewPeerConnection(pion.Configuration{})
	must(t, err)
	defer pc.Close()
	webRTCAddVideo(t, pc)
	packets := make(chan *rtp.Packet, 2048)
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		for {
			p, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			select {
			case packets <- p:
			default:
			}
		}
	})
	webRTCWHEP(t, s, pc)
	deadline := time.After(waitTimeout)
	for frames := 0; frames < 5; {
		select {
		case p := <-packets:
			if p.Marker {
				frames++
			}
		case <-deadline:
			t.failf("initial video missing before loss")
		}
	}
	loss.armed.Store(true)
	var missing webRTCLostPacket
	select {
	case missing = <-loss.lost:
	case <-time.After(5 * time.Second):
		t.failf("no SRTP datagram dropped")
	}
	deadline = time.After(5 * time.Second)
	repaired := false
	for frames := 0; !repaired || frames < 5; {
		select {
		case p := <-packets:
			if p.SSRC != missing.ssrc {
				continue
			}
			if p.SequenceNumber == missing.seq && p.Timestamp == missing.timestamp && len(p.Payload) != 0 {
				repaired = true
			}
			if p.Marker && int32(p.Timestamp-missing.timestamp) > 0 {
				frames++
			}
		case <-deadline:
			t.failf("NACK repair missing or video stopped: lost=%+v repaired=%t frames=%d", missing, repaired, frames)
		}
	}
	must(t, os.WriteFile(filepath.Join(s.dir, "nack.txt"), []byte(fmt.Sprintf("Dropped and recovered RTP: SSRC=%d sequence=%d timestamp=%d\n", missing.ssrc, missing.seq, missing.timestamp)), 0600))
}

// Forward one RTSP/TCP session without modifying any messages. Inspect the
// interleaved RTP/RTCP records, so a browser PLI must actually reach the source.
func copyRTSPFeedback(dst io.Writer, src io.Reader, observe func(byte, []byte)) error {
	rd := bufio.NewReader(src)
	for {
		first, err := rd.Peek(1)
		if err != nil {
			return err
		}
		if first[0] == '$' {
			var header [4]byte
			if _, err = io.ReadFull(rd, header[:]); err != nil {
				return err
			}
			b := make([]byte, int(binary.BigEndian.Uint16(header[2:])))
			if _, err = io.ReadFull(rd, b); err != nil {
				return err
			}
			if _, err = dst.Write(header[:]); err != nil {
				return err
			}
			if _, err = dst.Write(b); err != nil {
				return err
			}
			observe(header[1], b)
			continue
		}
		length := 0
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return err
			}
			if _, err = io.WriteString(dst, line); err != nil {
				return err
			}
			if strings.TrimSpace(line) == "" {
				break
			}
			if key, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(key, "Content-Length") {
				length, err = strconv.Atoi(strings.TrimSpace(value))
				if err != nil || length < 0 || length > 1<<20 {
					return fmt.Errorf("invalid RTSP content length: %s", value)
				}
			}
		}
		if _, err = io.CopyN(dst, rd, int64(length)); err != nil {
			return err
		}
	}
}

func webRTCPLI(t *scenario, root, executable string) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	var upstreamSSRC atomic.Uint32
	feedback := make(chan uint32, 16)
	proxyErr := make(chan error, 1)
	s := newWebRTCConfiguredServer(t, root, executable, nil, "", map[string]any{
		"loopback": true, "networks": []string{"udp4"}, "ips": []string{"127.0.0.1"},
	}, func(s *server, c map[string]any) {
		streams := streamsConfig(c)
		streams["camera"] = "ffmpeg:fixture.mp4#video=copy"
		streams["base"] = "rtsp://" + ln.Addr().String() + "/camera#backchannel=0#keyframe=pli"
		go func() {
			client, err := ln.Accept()
			if err != nil {
				proxyErr <- err
				return
			}
			defer client.Close()
			upstream, err := net.DialTimeout("tcp", strings.TrimPrefix(s.rtsp, "rtsp://"), 5*time.Second)
			if err != nil {
				proxyErr <- err
				return
			}
			defer upstream.Close()
			go func() {
				defer client.Close()
				_ = copyRTSPFeedback(client, upstream, func(channel byte, b []byte) {
					if channel == 0 && len(b) >= 12 {
						upstreamSSRC.Store(binary.BigEndian.Uint32(b[8:12]))
					}
				})
			}()
			proxyErr <- copyRTSPFeedback(upstream, client, func(channel byte, b []byte) {
				if channel != 1 {
					return
				}
				packets, _ := rtcp.Unmarshal(b)
				for _, packet := range packets {
					if pli, ok := packet.(*rtcp.PictureLossIndication); ok {
						select {
						case feedback <- pli.MediaSSRC:
						default:
						}
					}
				}
			})
		}()
	})
	pc := webRTCPeer(t, pion.RTPTransceiverDirectionRecvonly)
	defer pc.Close()
	counts := watchWebRTC(pc)
	webRTCWHEP(t, s, pc)
	eventually(t, waitTimeout, "video from RTSP source", func() bool { return counts.video.Load() >= 5 && upstreamSSRC.Load() != 0 })
	// Drain any initial feedback; send PLI until the RTSP source receives it.
	for len(feedback) > 0 {
		<-feedback
	}
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		must(t, pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: counts.videoSSRC.Load()}}))
		select {
		case ssrc := <-feedback:
			require(t, ssrc == upstreamSSRC.Load(), "PLI targets wrong RTSP SSRC: %d, want %d", ssrc, upstreamSSRC.Load())
			before := counts.video.Load()
			eventually(t, waitTimeout, "video after PLI", func() bool { return counts.video.Load() >= before+5 })
			return
		case err := <-proxyErr:
			t.failf("RTSP feedback proxy: %v", err)
		case <-deadline:
			t.failf("browser PLI did not reach the RTSP source")
		case <-ticker.C:
		}
	}
}

func webRTCConcurrent(t *scenario, root, binary string) {
	const clients = 4
	s := newWebRTCConfiguredServer(t, root, binary, nil, fmt.Sprintf("127.0.0.1:%d/udp", webRTCFreePort(t)), map[string]any{
		"loopback": true, "networks": []string{"udp4"}, "ips": []string{"127.0.0.1"},
	}, func(_ *server, c map[string]any) {
		streamsConfig(c)["base"] = "ffmpeg:fixture.mp4#video=copy#audio=pcma"
	})
	var pcs [clients]*pion.PeerConnection
	var counts [clients]*webRTCCounts
	var offers [clients]string
	for i := range pcs {
		pc := webRTCNewPeer(t, pion.Configuration{})
		pcs[i] = pc
		defer pc.Close()
		webRTCAddVideo(t, pc)
		webRTCAddAudio(t, pc)
		counts[i] = watchWebRTC(pc)
		offers[i] = webRTCOffer(t, pc)
		must(t, os.WriteFile(filepath.Join(s.dir, fmt.Sprintf("offer-%d.sdp", i)), []byte(offers[i]), 0600))
	}
	// All offers are ready before the barrier. No scenario assertion is called
	// from the request goroutines; collect their results on the main goroutine.
	type result struct {
		i      int
		answer []byte
		err    error
	}
	results := make(chan result, clients)
	start := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	for i, offer := range offers {
		go func(i int, offer string) {
			<-start
			answer, err := webRTCPostOffer(ctx, s.api("webrtc", "src", "base"), offer)
			results <- result{i, answer, err}
		}(i, offer)
	}
	close(start)
	for range pcs {
		r := <-results
		must(t, r.err)
		must(t, os.WriteFile(filepath.Join(s.dir, fmt.Sprintf("answer-%d.sdp", r.i)), r.answer, 0600))
		must(t, pcs[r.i].SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: string(r.answer)}))
	}
	eventually(t, waitTimeout, "all WebRTC clients receiving media", func() bool {
		for _, c := range counts {
			if c.video.Load() < 5 || c.audio.Load() < 10 {
				return false
			}
		}
		return true
	})
	children := s.children(t)
	require(t, len(children) == 1, "expected one shared FFmpeg source, got %v", children)
	pid := strings.Fields(children[0])[0]
	must(t, pcs[0].Close())
	must(t, pcs[1].Close())
	v2, v3 := counts[2].video.Load(), counts[3].video.Load()
	a2, a3 := counts[2].audio.Load(), counts[3].audio.Load()
	eventually(t, waitTimeout, "remaining WebRTC clients after disconnect", func() bool {
		return counts[2].video.Load() >= v2+10 && counts[3].video.Load() >= v3+10 && counts[2].audio.Load() >= a2+20 && counts[3].audio.Load() >= a3+20
	})
	children = s.children(t)
	require(t, len(children) == 1 && strings.Fields(children[0])[0] == pid, "shared source restarted: %v", children)
	// Close the remaining clients before the existing runner checks source
	// cleanup. ICE disconnect detection may take several seconds.
	must(t, pcs[2].Close())
	must(t, pcs[3].Close())
}

func webRTCPostOffer(ctx context.Context, address, offer string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(offer))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/sdp")
	res, err := localHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("WHEP HTTP %d: %s", res.StatusCode, b)
	}
	return b, nil
}
