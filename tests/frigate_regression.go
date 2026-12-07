package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pion "github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"golang.org/x/net/websocket"
)

func frigateMicrophoneProbe(t *scenario, root, binary string) {
	cam := newCompatibilityCamera(t, root)
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) { streamsConfig(c)["camera"] = cam.url("stream") }})
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	recording := s.capture(t, "recording", s.rtspInput("camera"), av, 16)
	eventually(t, waitTimeout, "Frigate recording from camera", func() bool {
		recording.alive(t)
		played, video, _, frames := cam.state("stream")
		return played == 1 && video == 1 && frames >= 20
	})
	for i := 0; i < 3; i++ {
		_, b := apiRequest(t, "GET", s.api("streams", "src", "camera", "video", "all", "audio", "all", "microphone", ""), "", "", 200)
		require(t, bytes.Contains(b, []byte("PCMA")) && bytes.Contains(b, []byte("H264")) && bytes.Contains(b, []byte("AAC")), "Frigate probe lost camera tracks: %s", b)
		played, video, talk, frames := cam.state("stream")
		require(t, played == 1 && video == 1 && talk == 0, "probe interrupted or duplicated RTSP sessions: played=%d video=%d talk=%d", played, video, talk)
		eventually(t, 3*time.Second, "recording after microphone probe", func() bool {
			recording.alive(t)
			p, v, b, f := cam.state("stream")
			info, err := s.info("camera")
			return p == 1 && v == 1 && b == 0 && f >= frames+5 && err == nil && len(info.Consumers) == 1
		})
	}
	recording.success(t)
	s.validate(t, "recording", av)
	eventually(t, waitTimeout, "camera sessions released", func() bool { p, v, b, _ := cam.state("stream"); return p == 1 && v == 0 && b == 0 })
}

func frigateReconnect(t *scenario, root, binary string) {
	cam := newCompatibilityCamera(t, root)
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) { streamsConfig(c)["camera"] = cam.url("stream") + "#backchannel=0" }})
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	recording := s.capture(t, "recording", append([]string{"-loglevel", "warning"}, s.rtspInput("camera")...), av, 16)
	eventually(t, waitTimeout, "recording before reconnect", func() bool { recording.alive(t); p, v, _, f := cam.state("stream"); return p == 1 && v == 1 && f >= 40 })
	_, _, _, before := cam.state("stream")
	require(t, cam.dropVideo("stream"), "could not disconnect camera")
	eventually(t, waitTimeout, "recording after upstream reconnect", func() bool {
		recording.alive(t)
		p, v, _, f := cam.state("stream")
		return p == 2 && v == 1 && f >= before+30
	})
	recording.success(t)
	log, err := os.ReadFile(recording.log)
	must(t, err)
	for _, warning := range []string{"non-monotonous dts", "non-monotonic dts", "dts out of order"} {
		require(t, !strings.Contains(strings.ToLower(string(log)), warning), "FFmpeg repaired invalid recording timestamps: %s", log)
	}
	s.validate(t, "recording", av)
	checkRecordingTimeline(t, s.dir, "recording.nut")
}

// FFmpeg is a real RTSP recording client. Inspect both clocks in the resulting
// file, not merely whether go2rtc opened a second upstream connection.
func checkRecordingTimeline(t *scenario, dir, target string) {
	b := run(t, dir, "recording-timestamps", "ffprobe", "-v", "error", "-show_packets", "-show_entries", "packet=stream_index,pts_time,dts_time", "-of", "json", target)
	must(t, os.WriteFile(filepath.Join(dir, "recording-timestamps.json"), b, 0644))
	var data struct {
		Packets []struct {
			Stream int    `json:"stream_index"`
			PTS    string `json:"pts_time"`
			DTS    string `json:"dts_time"`
		} `json:"packets"`
	}
	must(t, json.Unmarshal(b, &data))
	type clock struct {
		first, last float64
		n           int
	}
	pts, dts := map[int]clock{}, map[int]clock{}
	check := func(clocks map[int]clock, stream int, value string) {
		if value == "" || value == "N/A" {
			return
		}
		v, err := strconv.ParseFloat(value, 64)
		must(t, err)
		c := clocks[stream]
		if c.n == 0 {
			c.first = v
		} else {
			require(t, v >= c.last && v-c.last <= 3, "recording clock discontinuity: stream=%d previous=%.3f next=%.3f", stream, c.last, v)
		}
		c.last = v
		c.n++
		clocks[stream] = c
	}
	for _, p := range data.Packets {
		check(pts, p.Stream, p.PTS)
		check(dts, p.Stream, p.DTS)
	}
	for _, clocks := range []map[int]clock{pts, dts} {
		require(t, len(clocks) == 2, "missing recording clocks: %+v", clocks)
		for _, c := range clocks {
			require(t, c.n > 60 && c.last-c.first >= 12 && c.last-c.first <= 18, "recording did not span reconnect: %+v", c)
		}
		a, b := clocks[0], clocks[1]
		require(t, a.last-b.last < 2 && b.last-a.last < 2, "audio/video timeline drift: %+v", clocks)
	}
	// Decode both tracks from the second half, after the camera restarted.
	ffmpeg(t, dir, "recording-after-reconnect", "-xerror", "-ss", "8", "-i", target, "-map", "0:v:0", "-map", "0:a:0", "-t", "4", "-f", "null", "-")
}

type frigateMSECase struct {
	name, source, offer, video, audio, mimeAudio string
	rate                                         int
}

const frigateMSEHEVC = "hvc1.1.6.L153.B0"

func frigateMSEScenarios(root, binary string) []testCase {
	// FLAC is negotiated from G.711/PCM by the MP4 consumer; it is not a
	// native FLAC passthrough source. The offered list is the browser's list.
	const avc = "avc1.640029"
	const aac = "mp4a.40.2"
	cases := []frigateMSECase{
		{"video-only", "#video=copy", avc + "," + aac, "h264", "", "", 0},
		{"aac", "#video=copy#audio=copy", avc + "," + aac, "h264", "aac", aac, 48000},
		{"opus", "#video=copy#audio=opus", avc + ",opus", "h264", "opus", "opus", 48000},
		{"pcma", "#video=copy#audio=pcma", avc + ",flac", "h264", "flac", "flac", 8000},
		{"pcmu", "#video=copy#audio=pcmu", avc + ",flac", "h264", "flac", "flac", 8000},
		{"hevc-aac", "#video=h265#audio=copy", frigateMSEHEVC + "," + aac, "hevc", "aac", aac, 48000},
		{"hevc-flac", "#video=h265#audio=pcma", frigateMSEHEVC + ",flac", "hevc", "flac", "flac", 8000},
		{"unsupported-audio", "#video=copy#audio=pcma", avc + "," + aac, "h264", "", "", 0},
	}
	var scenarios []testCase
	for _, tc := range cases {
		scenarios = append(scenarios, testCase{"FrigateMSECodecs-" + tc.name, func(t *scenario) { frigateMSECodecs(t, root, binary, tc) }})
	}
	return scenarios
}

func frigateMSECodecs(t *scenario, root, binary string, tc frigateMSECase) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["api"].(map[string]string)["origin"] = "*"
		c["ffmpeg"].(map[string]string)["h265"] = "-c:v libx265 -preset ultrafast -tune zerolatency -g 10 -x265-params pools=1:frame-threads=1 -pix_fmt yuv420p"
		streamsConfig(c)[tc.name] = "ffmpeg:fixture.mp4" + tc.source
	}})
	data, contentType := frigateMSESample(t, s, tc.name, tc.offer)
	mt, params, err := mime.ParseMediaType(contentType)
	must(t, err)
	require(t, mt == "video/mp4", "%s: invalid MIME %s", tc.name, contentType)
	var gotVideo, gotAudio bool
	for _, codec := range strings.Split(params["codecs"], ",") {
		codec = strings.TrimSpace(codec)
		switch {
		case tc.video == "h264" && strings.HasPrefix(codec, "avc1."):
			_, err := strconv.ParseUint(strings.TrimPrefix(codec, "avc1."), 16, 24)
			require(t, err == nil && len(codec) == 11 && !gotVideo, "%s: invalid AVC MIME %s", tc.name, contentType)
			gotVideo = true
		case tc.video == "hevc" && codec == frigateMSEHEVC:
			require(t, !gotVideo, "duplicate video codec")
			gotVideo = true
		case tc.mimeAudio != "" && codec == tc.mimeAudio:
			require(t, !gotAudio, "duplicate audio codec")
			gotAudio = true
		default:
			t.failf("%s: unexpected negotiated codec %s", tc.name, codec)
		}
	}
	require(t, gotVideo && gotAudio == (tc.audio != ""), "%s: wrong negotiated MIME %s", tc.name, contentType)
	target := tc.name + ".mp4"
	must(t, os.WriteFile(filepath.Join(s.dir, target), data, 0644))
	tracks := probe(t, s.dir, tc.name, target)
	video, audio := false, false
	for _, tr := range tracks {
		switch tr.Kind {
		case "video":
			require(t, !video && tr.Codec == tc.video, "%s: unexpected video %+v", tc.name, tr)
			checkVideo(t, s.dir, tc.name, target, tr, 160, 120)
			video = true
		case "audio":
			require(t, !audio && tr.Codec == tc.audio, "%s: unexpected audio %+v", tc.name, tr)
			if tr.Codec == "opus" && tr.Channels == 2 { // Opus RTP commonly advertises stereo even for a mono source.
				require(t, tr.Rate == "48000", "unexpected Opus clock: %+v", tr)
				wav := tc.name + "-mono.wav"
				ffmpeg(t, s.dir, tc.name+"-mono", "-xerror", "-i", target, "-map", "0:a:0", "-ac", "1", "-c:a", "pcm_s16le", wav)
				decoded := probe(t, s.dir, tc.name+"-mono", wav)
				require(t, len(decoded) == 1, "unexpected decoded Opus tracks")
				checkAudio(t, s.dir, tc.name, wav, decoded[0], tc.rate)
			} else {
				checkAudio(t, s.dir, tc.name, target, tr, tc.rate)
			}
			audio = true
		default:
			t.failf("%s: unexpected MP4 track %+v", tc.name, tr)
		}
	}
	require(t, video && audio == (tc.audio != ""), "%s: wrong MP4 tracks %+v", tc.name, tracks)
	eventually(t, waitTimeout, "MSE source stopped: "+tc.name, func() bool {
		v, err := s.info(tc.name)
		return err == nil && activeProducers(v) == 0 && len(v.Consumers) == 0 && len(s.children(t)) == 0
	})
}

func frigateMSESample(t *scenario, s *server, name, offer string) ([]byte, string) {
	address := "ws" + strings.TrimPrefix(s.api("ws", "src", name), "http")
	conn, err := compatibilityWS("tcp", strings.TrimPrefix(s.http, "http://"), address, "http://frigate.local", nil)
	must(t, err)
	defer conn.Close()
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, compatibilityJSON.Send(conn, map[string]string{"type": "mse", "value": offer}))
	must(t, conn.SetReadDeadline(time.Now().Add(15*time.Second)))
	var reply struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	must(t, compatibilityJSON.Receive(conn, &reply))
	require(t, reply.Type == "mse", "%s: MSE negotiation failed: %+v", name, reply)
	var data bytes.Buffer
	boxes := map[string]int{}
	end := time.Now().Add(5 * time.Second)
	must(t, conn.SetReadDeadline(end.Add(5*time.Second)))
	for time.Now().Before(end) {
		var b []byte
		must(t, compatibilityBinary.Receive(conn, &b))
		require(t, data.Len()+len(b) <= 16<<20, "MSE data limit")
		data.Write(b)
	}
	for b := data.Bytes(); len(b) != 0; {
		require(t, len(b) >= 8, "truncated MP4 header")
		n := int(binary.BigEndian.Uint32(b))
		require(t, n >= 8 && n <= len(b), "invalid MP4 box size %d", n)
		boxes[string(b[4:8])]++
		b = b[n:]
	}
	require(t, boxes["ftyp"] == 1 && boxes["moov"] == 1 && boxes["moof"] > 0 && boxes["mdat"] > 0, "invalid MSE fragments: %v", boxes)
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, conn.Close())
	return data.Bytes(), reply.Value
}

func frigateTwoWayAudio(t *scenario, root, binary string) {
	cam := newCompatibilityCamera(t, root)
	s := newWebRTCConfiguredServer(t, root, binary, nil, "", map[string]any{"loopback": true, "networks": []string{"udp4"}, "ips": []string{"127.0.0.1"}}, func(_ *server, c map[string]any) {
		c["api"].(map[string]string)["origin"] = "*"
		streamsConfig(c)["camera"] = cam.url("stream") + "#backchannel=0"
		streamsConfig(c)["camera_talk"] = []string{cam.url("stream"), "ffmpeg:camera_talk#audio=pcma"}
	})
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	recording := s.capture(t, "recording", s.rtspInput("camera"), av, 20)
	eventually(t, waitTimeout, "Frigate recording started", func() bool { recording.alive(t); p, v, _, f := cam.state("stream"); return p == 1 && v == 1 && f >= 10 })
	pc := webRTCNewPeer(t, pion.Configuration{})
	defer pc.Close()
	webRTCAddVideo(t, pc)
	webRTCAddAudio(t, pc)
	counts := watchWebRTC(pc)
	address := "ws" + strings.TrimPrefix(s.api("ws", "src", "camera_talk"), "http")
	conn, err := compatibilityWS("tcp", strings.TrimPrefix(s.http, "http://"), address, "http://frigate.local", nil)
	must(t, err)
	defer conn.Close()
	frigateTalkOffer(t, conn, pc, true)
	eventually(t, waitTimeout, "Frigate live view while recording", func() bool { return counts.video.Load() >= 5 && counts.audio.Load() >= 5 })
	played, video, _, _ := cam.state("stream")
	require(t, played == 2 && video == 2, "expected separate recording and talk sessions")
	mic, err := pion.NewTrackLocalStaticSample(pion.RTPCodecCapability{MimeType: pion.MimeTypePCMA, ClockRate: 8000}, "mic", "browser")
	must(t, err)
	sender, err := pc.AddTrack(mic)
	must(t, err)
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	frigateTalkOffer(t, conn, pc, false)
	payload := ffmpeg(t, s.dir, "microphone-tone", "-f", "lavfi", "-i", "sine=frequency=1500:sample_rate=8000", "-t", "0.02", "-c:a", "pcm_alaw", "-f", "alaw", "-")
	require(t, len(payload) == 160, "unexpected microphone payload")
	before := counts.video.Load()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	got := 0
	for got < 8192 {
		select {
		case <-ticker.C:
			must(t, mic.WriteSample(media.Sample{Data: payload, Duration: 20 * time.Millisecond}))
		case b := <-cam.mic:
			require(t, len(b) > 0, "empty microphone RTP")
			for i, value := range b {
				require(t, value == payload[(got+i)%len(payload)], "camera received wrong microphone data at byte %d", got+i)
			}
			got += len(b)
		case <-timer.C:
			t.failf("camera received only %d microphone bytes", got)
		}
	}
	played, video, talk, frames := cam.state("stream")
	require(t, played == 2 && video == 2 && talk == 1 && counts.video.Load() > before, "microphone interrupted playback or recording")
	must(t, conn.SetWriteDeadline(time.Now().Add(time.Second)))
	must(t, conn.Close())
	must(t, pc.Close())
	eventually(t, waitTimeout, "recording continues after talk disconnect", func() bool {
		recording.alive(t)
		p, v, b, f := cam.state("stream")
		return p == 2 && v == 1 && b == 0 && f >= frames+10
	})
	recording.success(t)
	s.validate(t, "recording", av)
	eventually(t, waitTimeout, "all camera sessions released", func() bool { _, v, b, _ := cam.state("stream"); return v == 0 && b == 0 })
}

func frigateTalkOffer(t *scenario, conn *websocket.Conn, pc *pion.PeerConnection, initial bool) {
	var offer string
	if initial {
		offer = webRTCOffer(t, pc)
	} else {
		desc, err := pc.CreateOffer(nil)
		must(t, err)
		must(t, pc.SetLocalDescription(desc))
		offer = pc.LocalDescription().SDP
	}
	deadline := time.Now().Add(waitTimeout)
	must(t, conn.SetReadDeadline(deadline))
	must(t, conn.SetWriteDeadline(deadline))
	must(t, compatibilityJSON.Send(conn, map[string]any{"type": "webrtc", "value": map[string]any{"type": "offer", "sdp": offer, "ice_servers": []any{}}}))
	answered, host := false, false
	var pending []string
	for !answered || (initial && !host) {
		var msg struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		}
		must(t, compatibilityJSON.Receive(conn, &msg))
		switch msg.Type {
		case "webrtc":
			var answer pion.SessionDescription
			must(t, json.Unmarshal(msg.Value, &answer))
			require(t, answer.Type == pion.SDPTypeAnswer, "invalid Frigate WebRTC answer")
			must(t, pc.SetRemoteDescription(answer))
			answered = true
			for _, c := range pending {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: c}))
			}
			pending = nil
		case "webrtc/candidate":
			var c string
			must(t, json.Unmarshal(msg.Value, &c))
			host = host || webRTCLoopbackCandidate(c)
			if answered || !initial {
				must(t, pc.AddICECandidate(pion.ICECandidateInit{Candidate: c}))
			} else {
				pending = append(pending, c)
			}
		case "error":
			t.failf("Frigate WebRTC signaling: %s", msg.Value)
		}
	}
}
