# App

The application module is responsible for reading configuration files, running other modules and setting up [logs](#log).

The configuration can be edited through the application's WebUI with code highlighting, syntax and specification checking.

- By default, go2rtc will search for the `go2rtc.yaml` config file in the current working directory
- go2rtc supports multiple config files:
  - `go2rtc -c config1.yaml -c config2.yaml -c config3.yaml`
- go2rtc supports inline config in multiple formats from the command line:
  - **YAML**: `go2rtc -c '{log: {format: text}}'`
  - **JSON**: `go2rtc -c '{"log":{"format":"text"}}'`
  - **key=value**: `go2rtc -c log.format=text`
- Each subsequent config will overwrite the previous one (but only for defined params)

```
go2rtc -config "{log: {format: text}}" -config /config/go2rtc.yaml -config "{rtsp: {listen: ''}}" -config /usr/local/go2rtc/go2rtc.yaml
```

or a simpler version

```
go2rtc -c log.format=text -c /config/go2rtc.yaml -c rtsp.listen='' -c /usr/local/go2rtc/go2rtc.yaml
```

## Output

Use `-o` (`--output`) to exchange media over stdin and stdout without running a local streaming server. The syntax is `-o 'stream?format=nut&video&audio&speaker'`.

- `format` - `nut` (default), `wav` (audio only), `mp4` (fragmented MP4), or `mjpeg` (video only)
- `video` - select a video track for stdout (e.g. `video=h264`)
- `audio` - select an audio track for stdout (e.g. `audio=aac`)
- `speaker` - send audio from stdin to a source with two-way audio support (only with `format=nut`)

Without media filters, one compatible video and audio track are selected if available. NUT selects existing tracks without transcoding. MP4 uses the same codec selection and native audio conversion as the [MP4 HTTP stream](../mp4/README.md#api-examples), with H.264, H.265 and AAC by default.

WAV selects a single audio track, preserving PCM (little-endian), PCMA or PCMU when available, or converting compatible audio to a supported format. Use `audio=s16le/16000` to select a specific output format.

MJPEG selects a JPEG or RAW video track and writes consecutive JPEG frames without multipart headers. RAW video is encoded to JPEG. Media filters do not apply to MJPEG output.

In output mode, the API, RTSP and WebRTC listeners are disabled by default, but can be enabled explicitly in the config. Keep logs on stderr (the default) to avoid corrupting stdout. Do not combine output with daemon mode (`-d`).

### Playback

Use FFplay to watch or listen to a stream directly from the command line. No separate config file is required:

```bash
# Video and audio
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o cam | ffplay -i pipe:0

# Video only
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?video' | ffplay -i pipe:0

# Audio only
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?audio' | ffplay -nodisp -i pipe:0

# Select H.264 and AAC tracks, if available
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?video=h264&audio=aac' | ffplay -i pipe:0

# Stream WAV audio with a specific format
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?format=wav&audio=s16le/16000' | ffplay -nodisp -i pipe:0

# Play an MJPEG camera
go2rtc -c streams.cam=http://192.168.1.123/stream.mjpeg -o 'cam?format=mjpeg' | ffplay -f mjpeg -i pipe:0
```

### Recording

Use fragmented MP4 to record a stream directly to a file without FFmpeg. Stop recording with Ctrl+C:

```bash
go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?format=mp4' > record.mp4
```

### Two-way audio

Use `speaker` to send audio to a camera that supports [two-way audio](../rtsp/README.md#two-way-audio). Replace the RTSP URL with your camera's backchannel-capable source. The input format is detected automatically (e.g. WAV or NUT). Go2rtc converts audio to the camera's format when supported.

```bash
# Play an audio file on the camera speaker
ffmpeg -re -i sound.mp3 -f wav - | go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?speaker' > /dev/null

# Two-way audio using a local microphone (Linux / ALSA)
ffmpeg -f alsa -i default -f wav - | go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o 'cam?video&audio&speaker' | ffplay -i pipe:0
```

With `speaker` alone, stdout contains only a metadata-only NUT header for backchannel discovery. Redirect it to `/dev/null` when using go2rtc directly. With `video` or `audio`, playback can continue after stdin closes.

See [Go2rtc as a source](../exec/README.md#go2rtc-as-a-source) for using the same pipe transport between two go2rtc processes without FFmpeg.

## Environment variables

There is support for loading external variables into the config. First, they will be loaded from [credential files](https://systemd.io/CREDENTIALS). If `CREDENTIALS_DIRECTORY` is not set, then the key will be loaded from an environment variable. If no environment variable is set, then the string will be left as-is.

```yaml
streams:
  camera1: rtsp://rtsp:${CAMERA_PASSWORD}@192.168.1.123/av_stream/ch0

rtsp:
  username: ${RTSP_USER:admin}   # "admin" if "RTSP_USER" not set
  password: ${RTSP_PASS:secret}  # "secret" if "RTSP_PASS" not set
```

## JSON Schema

Editors like [GoLand](https://www.jetbrains.com/go/) and [VS Code](https://code.visualstudio.com/) support autocomplete and syntax validation.

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/AlexxIT/go2rtc/master/www/schema.json
```

or from a running go2rtc:

```yaml
# yaml-language-server: $schema=http://localhost:1984/schema.json
```

## Defaults

- Default values may change in updates
- FFmpeg module has many presets, they are not listed here because they may also change in updates

```yaml
api:
  listen: ":1984"  # default public port for WebUI and HTTP API

ffmpeg:
  bin: "ffmpeg"    # default binary path for FFmpeg

log:
  level: "info"    # default log level
  output: "stderr"
  time: "UNIXMS"

rtsp:
  listen: ":8554"  # default public port for RTSP server
  default_query: "video&audio"

srtp:
  listen: ":8443"  # default public port for SRTP server (used for HomeKit)

webrtc:
  listen: ":8555"  # default public port for WebRTC server (TCP and UDP)
  ice_servers:
    - urls: [ "stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302" ]
```

## Log

You can set different log levels for different modules.

```yaml
log:
  format: ""        # empty (default, autodetect color support), color, json, text 
  level: "info"     # disabled, trace, debug, info (default), warn, error
  output: "stderr"  # empty (only to memory), stderr (default), stdout
  time: "UNIXMS"    # empty (disable timestamp), UNIXMS (default), UNIXMICRO, UNIXNANO
  
  api: trace   # module name: log level
```

Modules: `api`, `streams`, `rtsp`, `webrtc`, `mp4`, `hls`, `mjpeg`, `hass`, `homekit`, `onvif`, `rtmp`, `webtorrent`, `wyoming`, `echo`, `exec`, `expr`, `ffmpeg`, `wyze`, `xiaomi`.
