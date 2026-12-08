package main

import (
	"bytes"
	"encoding/binary"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Contracts exercised by Frigate's go2rtc service and MsePlayer.
func frigate(t *scenario, root, executable string) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	must(t, err)
	ffmpegPath, err = filepath.Abs(ffmpegPath)
	must(t, err)
	s := newConfiguredServer(t, root, executable, serverOptions{
		beforeConfig: []string{"-config=go2rtc_homekit.yml"},
		yamlConfig:   true,
		configure: func(s *server, c map[string]any) {
			// Frigate loads its generated config second, but writes API
			// changes into the first (persistent HomeKit) config file.
			must(t, os.WriteFile(filepath.Join(s.dir, "go2rtc_homekit.yml"), []byte("# persistent config\n"), 0600))
			c["api"].(map[string]string)["origin"] = "*"
			c["exec"] = map[string]any{"allow_paths": []string{ffmpegPath}}
			c["ffmpeg"].(map[string]string)["bin"] = ffmpegPath
			c["streams"] = map[string]any{"camera": streamsConfig(c)["base"]}
		},
	})
	// Frigate's watchdog and stream metadata API use these endpoints.
	h, _ := apiRequest(t, "GET", s.api("streams"), "", "", 200)
	require(t, h.Get("Access-Control-Allow-Origin") == "*", "Frigate CORS missing")
	apiRequest(t, "GET", s.api("streams", "src", "missing"), "", "", 404)
	apiRequest(t, "GET", s.api("streams", "src", "camera"), "", "", 200)
	secondary := filepath.Join(s.dir, "go2rtc.yaml")
	before, err := os.ReadFile(secondary)
	must(t, err)
	apiRequest(t, "PUT", s.api("streams", "name", "dynamic", "src", s.rtsp+"/camera"), "", "", 200)
	apiRequest(t, "GET", s.api("streams", "src", "dynamic"), "", "", 200)
	primary, err := os.ReadFile(filepath.Join(s.dir, "go2rtc_homekit.yml"))
	must(t, err)
	var persistent struct {
		Streams map[string][]string `yaml:"streams"`
	}
	must(t, yaml.Unmarshal(primary, &persistent))
	require(t, slices.Equal(persistent.Streams["dynamic"], []string{s.rtsp + "/camera"}), "wrong source saved in Frigate's primary config: %s", primary)
	after, err := os.ReadFile(secondary)
	must(t, err)
	require(t, bytes.Equal(before, after), "Frigate's generated config was modified")
	apiRequest(t, "DELETE", s.api("streams", "src", "dynamic"), "", "", 200)
	apiRequest(t, "GET", s.api("streams", "src", "dynamic"), "", "", 404)
	primary, err = os.ReadFile(filepath.Join(s.dir, "go2rtc_homekit.yml"))
	must(t, err)
	persistent.Streams = nil
	must(t, yaml.Unmarshal(primary, &persistent))
	_, exists := persistent.Streams["dynamic"]
	require(t, !exists, "API deletion not saved in primary config: %s", primary)
	after, err = os.ReadFile(secondary)
	must(t, err)
	require(t, bytes.Equal(before, after), "Frigate generated config changed after deletion")

	// A Frigate FFmpeg recording and a browser live view must share the same
	// producer. Exercise the actual MSE WebSocket protocol, not HTTP MP4.
	av := mediaSpec{"h264", "aac", 160, 120, 48000}
	recording := s.capture(t, "recording", s.rtspInput("camera"), av, 20)
	eventually(t, waitTimeout, "Frigate RTSP recording", func() bool {
		recording.alive(t)
		v, err := s.info("camera")
		return err == nil && activeProducers(v) == 1 && len(v.Consumers) == 1
	})
	address := "ws" + strings.TrimPrefix(s.api("ws", "src", "camera"), "http")
	conn, err := compatibilityWS("tcp", strings.TrimPrefix(s.http, "http://"), address, "http://frigate.local", nil)
	must(t, err)
	defer conn.Close()
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, compatibilityJSON.Send(conn, map[string]string{"type": "mse", "value": "avc1.640029,mp4a.40.2"}))
	must(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	var reply struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	must(t, compatibilityJSON.Receive(conn, &reply))
	require(t, reply.Type == "mse", "unexpected Frigate MSE response: %+v", reply)
	mediaType, params, err := mime.ParseMediaType(reply.Value)
	must(t, err)
	codecs := strings.Split(params["codecs"], ",")
	require(t, mediaType == "video/mp4" && len(codecs) == 2 && slices.Contains(codecs, "mp4a.40.2"), "unexpected Frigate MSE MIME: %q", reply.Value)
	var h264 bool
	for _, codec := range codecs {
		if profile, ok := strings.CutPrefix(codec, "avc1."); ok && len(profile) == 6 {
			_, err := strconv.ParseUint(profile, 16, 24)
			h264 = err == nil
		}
	}
	require(t, h264, "missing valid AVC codec in Frigate MSE MIME: %q", reply.Value)
	v, err := s.info("camera")
	must(t, err)
	require(t, activeProducers(v) == 1 && len(v.Consumers) == 2, "Frigate RTSP and MSE did not share a producer: %+v", v)
	// FFmpeg recording is a sibling of go2rtc, not its child.
	require(t, len(s.children(t)) == 1, "expected one source process: %v", s.children(t))
	var data bytes.Buffer
	end := time.Now().Add(4 * time.Second)
	must(t, conn.SetReadDeadline(end.Add(5*time.Second)))
	for time.Now().Before(end) {
		var b []byte
		must(t, compatibilityBinary.Receive(conn, &b))
		require(t, data.Len()+len(b) <= 16<<20, "unexpected MSE data volume")
		data.Write(b)
	}
	must(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	must(t, conn.Close())
	eventually(t, 3*time.Second, "Frigate MSE disconnected while RTSP continues", func() bool {
		recording.alive(t)
		v, err := s.info("camera")
		return err == nil && activeProducers(v) == 1 && len(v.Consumers) == 1
	})
	boxes := map[string]int{}
	for b := data.Bytes(); len(b) != 0; {
		require(t, len(b) >= 8, "truncated MP4 box header")
		n := int(binary.BigEndian.Uint32(b))
		require(t, n >= 8 && n <= len(b), "invalid MP4 box size: %d (%d remaining)", n, len(b))
		boxes[string(b[4:8])]++
		b = b[n:]
	}
	require(t, boxes["ftyp"] == 1 && boxes["moov"] == 1 && boxes["moof"] > 0 && boxes["mdat"] > 0, "invalid fragmented MP4 stream: %v", boxes)
	target := "mse.mp4"
	must(t, os.WriteFile(filepath.Join(s.dir, target), data.Bytes(), 0644))
	tracks := probe(t, s.dir, "mse", target)
	require(t, len(tracks) == 2, "unexpected Frigate MSE tracks: %+v", tracks)
	var video, audio bool
	for _, tr := range tracks {
		switch tr.Kind {
		case "video":
			require(t, tr.Codec == "h264", "unexpected MSE video: %+v", tr)
			checkVideo(t, s.dir, "mse", target, tr, 160, 120)
			video = true
		case "audio":
			require(t, tr.Codec == "aac", "unexpected MSE audio: %+v", tr)
			checkAudio(t, s.dir, "mse", target, tr, 48000)
			audio = true
		}
	}
	require(t, video && audio, "Frigate MSE missing tracks: %+v", tracks)
	recording.success(t)
	s.validate(t, "recording", av)
}
