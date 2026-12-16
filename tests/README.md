# Integration tests

Black-box tests of the go2rtc executable using synthetic video and audio, local network connections and isolated processes. No physical cameras, cloud services or Docker images are required.

## Requirements

- Linux with IPv4 and IPv6 loopback, a non-loopback IPv4 interface and `/proc`
- Go version specified in `go.mod`
- FFmpeg 5+ with libx264, libx265 and libopus, and FFprobe

## Run

From the repository root:

```sh
go build -o /tmp/go2rtc .
go run ./tests -bin /tmp/go2rtc
```

Run selected scenarios or list available tests:

```sh
go run ./tests -list
go run ./tests -bin /tmp/go2rtc -run '^(HomeAssistant|Frigate)'
go run ./tests -bin /tmp/go2rtc -run 'WebRTC' -failfast
go run ./tests -bin /tmp/go2rtc -run '^(Output|ExecOutput)' -failfast
go run ./tests -bin /tmp/go2rtc -parallel 2
```

| Option | Description | Default |
| --- | --- | --- |
| `-bin` | Path to the go2rtc executable | `$GO2RTC_BIN` or `./go2rtc` |
| `-artifacts` | Directory for test artifacts | `$GO2RTC_ARTIFACTS` or the OS temp directory |
| `-run` | Regular expression matching scenario names | `.` (all) |
| `-list` | List matching scenarios without running them | `false` |
| `-parallel` | Maximum number of concurrent scenarios | `1` |
| `-failfast` | Stop starting new scenarios after a failure; wait for running scenarios and cleanup | `false` |

Each scenario has its own server process, ports and artifacts. Increase `-parallel` cautiously on machines with limited CPU resources.

The suite is also available through the **App tests** GitHub Actions workflow, with `run`, `parallel` (default `2`) and `failfast` inputs. It is not executed by `go test ./...`. Exit codes: `0` success, `1` test failure, `2` invalid options or missing prerequisites.

## Coverage

- **Protocols:** RTSP, RTMP, HTTP, WebSocket, WHIP and WHEP, including publishing, playback and relaying.
- **Media:** H.264, H.265, AAC, Opus, G.711 and PCM; MP4, HLS, MPEG-TS, FLV, MJPEG, JPEG, Y4M, AAC and WAV outputs.
- **FFmpeg and exec:** transcoding, track selection, rotation, multiple sources, stdout and RTSP `{output}`, audio backchannel, startup failures, timeouts, reconnects and process cleanup.
- **WebRTC:** ICE over TCP and UDP, STUN/TURN, candidate filtering and priorities, two-way audio, renegotiation, NACK recovery and PLI forwarding.
- **API and streams:** authentication, CORS, allowed paths, module and listener configuration, preload, config precedence, unsafe source rejection and shared producers with concurrent consumers.
- **Home Assistant:** single managed configuration, Unix socket, Basic auth, startup marker, API version and response formats, dynamic streams, credential masking, preload lifecycle, resized snapshots, Trickle ICE and non-loopback ICE with local STUN/TURN, video-only and generic cameras, concurrent viewers and independent preload requests.
- **Frigate:** multiple configuration files, persistent API updates, healthcheck, CORS, RTSP recording during microphone probes and two-way audio; MSE playback and codec negotiation across H.264/H.265, AAC, Opus and G.711-to-FLAC combinations.

Compatibility scenarios reproduce the external API and protocol contracts of Home Assistant and Frigate without running the applications themselves. Their WebSocket client is independent of go2rtc's implementation. Real browser playback, hardware acceleration and camera-specific protocols are outside the scope of this suite.

## Known issues

The following regression scenarios are temporarily disabled until the underlying issues are fixed:

- **`FrigateReconnect`** ([#2404](https://github.com/AlexxIT/go2rtc/issues/2404)): after a producer reconnects, new RTP sequence numbers and timestamps can disrupt existing RTSP consumers, causing recording failures or audio/video timeline discontinuities.

## Validation and artifacts

FFprobe verifies codecs, tracks and media properties. FFmpeg decodes recorded samples to check frame count, motion, contrast, audio level and tone frequency. Tests also verify process cleanup and that shared streams remain active when individual consumers disconnect.

Each run saves configuration files, logs, recordings and FFprobe reports in its own artifact directory, including on failure. GitHub Actions uploads these artifacts for debugging.
