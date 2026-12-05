# Integration tests

Black-box tests of the compiled go2rtc executable. No go2rtc package imports,
external cameras, cloud services or Docker images. The WebRTC tests use the
existing Pion and WebSocket dependencies; no additional Go modules are required.

WebRTC scenarios (`-run WebRTC`) cover complete WHIP ICE gathering with default
and explicit IP filters, and Home Assistant-style WebSocket offers containing
`ice_servers`. Local STUN and authenticated TCP TURN servers verify that only
one STUN source socket and one TURN connection are needed for IPv4, a relay candidate
is actually allocated, the STUN related address respects the IP filter, and
Docker host candidates are suppressed. The WebSocket client must receive H.264
RTP over a host candidate pair. No public ICE servers are contacted.

Configuration scenarios inspect complete SDP answers for fixed TCP/UDP/both
listeners, random UDP, UDP port ranges, IPv4/IPv6, loopback and interface/IP/host
candidate filters (including empty and nonmatching lists), offer ICE server
inheritance and explicit empty overrides, manual candidates
and their priority, and `stun:port` discovery. `ice_servers: []` keeps all other
scenarios offline. Media scenarios publish FFmpeg-generated G.711 audio via
WHIP and verify it through RTSP, receive WHEP H.264 on a fixed UDP port and
through a real client-side TURN relay, and exercise the native WebRTC client
through WHEP and WebSocket sources with FFmpeg recording and decoding.
IPv6 requires the standard Linux IPv6 loopback interface.

Live WebRTC scenarios exercise two-way G.711 audio and microphone activation
via renegotiation on the same connection (one video track and shared camera
process), actual TCP-only ICE media, automatic NACK repair after dropping one
SRTP datagram at the receiver socket, and PLI forwarding to an RTSP source.
Four WHEP clients connect concurrently, share one FFmpeg process, and continue
receiving audio/video after two clients disconnect. The microphone sink checks
exact bytes using the existing exec fixture. The tests use loopback only.

## Run locally (Linux)

Requires the Go version from `go.mod`, FFmpeg 5+ with libx264 and
ffprobe, and `ps` (procps). The GitHub Actions job uses Ubuntu 24.04.

From the repository root:

```sh
go build -o /tmp/go2rtc .
go build -o /tmp/go2rtc-test ./examples/tests
/tmp/go2rtc-test -bin /tmp/go2rtc -artifacts /tmp/go2rtc-integration
```

Or run without building the test runner first:

```sh
go run ./examples/tests -bin /tmp/go2rtc
```

Select scenarios by regular expression, list them, or stop on the first failure:

```sh
/tmp/go2rtc-test -list
/tmp/go2rtc-test -bin /tmp/go2rtc -run '^ExecBackchannel$'
/tmp/go2rtc-test -bin /tmp/go2rtc -run 'RTSP|RTMP' -failfast
```

The runner is a regular Go executable, not a `go test` package. Normal
`go test ./...` can compile it but does not execute integration scenarios.
`-bin` and `-artifacts` default to `GO2RTC_BIN` (or `./go2rtc`) and
`GO2RTC_ARTIFACTS` (or the OS temp directory), respectively.
`-run '^MediaValidators$'` needs FFmpeg and FFprobe only, no go2rtc binary.
The exit status is 0 for success, 1 for failed scenarios or fixture generation,
and 2 for invalid options or missing prerequisites. GitHub Actions applies a
12-minute step timeout in addition to the per-process deadlines.

## Coverage

- FFmpeg file sources, stream copy, named stream input and video transcoding.
- RTSP server playback and publishing, native RTSP client relay.
- RTMP server playback and publishing, native HTTP client and HTTP ingest.
- MPEG-TS, fragmented MP4, FLV, HLS (TS and fMP4), MJPEG, Y4M, JPEG snapshots.
- AAC and WAV stdout pipes, native PCM-to-FLAC conversion in MP4.
- Exec stdout, RTSP `{output}`, backchannel stdin with a real FFmpeg sink.
- Failed startup, startup timeouts (pipe and RTSP), source fallback, recovery,
  shared producer with two consumers, and subprocess cleanup.

The suite generates a moving 160x120 H.264 test pattern and a 997 Hz AAC mono
tone. FFmpeg records samples from go2rtc without transcoding into NUT files
(on the **client side** only). FFprobe verifies the selected codec(s), resolution,
sample rate and channel count. FFmpeg then decodes the recorded media; tests
check frame count, changing frames, image contrast, audio sample count, RMS and
frequency. Snapshot and backchannel outputs are validated separately.

Each test launches its own go2rtc process with an isolated configuration,
working directory and loopback ports. All subprocesses and readiness checks
have deadlines. After the client disconnects, tests wait for go2rtc's direct
children (including zombies) and processes in the test working directory to
exit. Failure cleanup also removes remaining processes from that directory.

Each run retains the configuration, go2rtc and FFmpeg logs, samples and FFprobe
JSON in its own artifact directory. GitHub Actions uploads these even on failure.
The current suite is Linux-only; browser-based WebRTC, ONVIF, camera/vendor
protocols, hardware acceleration and other platforms are outside its scope.

Additional scenarios cover simultaneous clients (six RTSP/MP4 clients sharing
one source), independent video/audio sources and self-referencing FFmpeg
transcoding, RTSP track filters and default query, multiple FFmpeg audio
outputs, rotation, preload and config precedence. API checks cover Basic auth
on loopback and non-loopback interfaces, the documented loopback exemption,
restricted API paths, custom base path/static directory/CORS, disabled
listeners/modules, and rejection of insecure dynamic sources. The remote-auth
scenario needs a non-loopback IPv4 interface; it uses only the local machine.
The RTSP metadata tests inspect all tracks, not just the first mapped tracks.

The exec lifecycle suite requires the refactored `pkg/exec` implementation.
The runner also acts as a deterministic subprocess via its private `-helper`
mode. `fixture.go` supplies the child modes and a small independent RTSP client;
only Go's standard library is used. PID markers include process start time.
The tests cover real reconnect on the same RTSP session, RTSP publisher
reconnect with unique URLs, disabled read timeout, WAV/raw PCM stdin (exact
bytes), a real FFmpeg WAV consumer, write timeout, closed stdin, process-group
TERM/escalation, fragmented/invalid headers, startup diagnostics and MJPEG.
