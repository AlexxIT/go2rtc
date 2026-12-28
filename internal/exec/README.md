# Exec

The exec source runs an external application and exchanges media with it using one of two transports:

- **pipe** - reads media from stdout and optionally writes audio to stdin. Supported formats include NUT, WAV, MJPEG, H.264/H.265 bitstream and MPEG-TS.
- **RTSP** - receives media from a local RTSP publisher. The command must contain the `{output}` placeholder, which is replaced with the local RTSP publishing URL.

The source can be used with:

- [FFmpeg](https://ffmpeg.org/) - go2rtc ffmpeg source is just a shortcut to exec source
- [FFplay](https://ffmpeg.org/ffplay.html) - play audio on your server
- [GStreamer](https://gstreamer.freedesktop.org/)
- [Raspberry Pi Cameras](https://www.raspberrypi.com/documentation/computers/camera_software.html)
- any of your own software

## Configuration

Exec commands support parameters (format: `exec:{command}#{param1}#{param2}`):

- `backchannel` - automatic by default, `1` for stdin-only audio, `0` to disable automatic backchannel discovery
- `format` - explicit backchannel format (`nut` by default, `wav`, `pcm`)
- `audio` - backchannel audio format (`codec[/clock_rate[/channels]]`)
- `killsignal` - signal sent to stop the process (numeric form, default 9)
- `killtimeout` - timeout before forced termination (default 5 seconds)
- `starttimeout` - startup timeout (default 30 seconds)
- `timeout` - streaming read or write timeout (default 5 seconds)

`starttimeout`, `timeout` and `killtimeout` accept seconds or Go duration strings (e.g. `500ms`, `5s`). Missing, invalid or zero values select the defaults; negative values disable the corresponding timeout.

For pipe sources, `starttimeout` covers format and backchannel discovery. For RTSP sources, it covers waiting for the local publisher to complete its handshake. The RTSP handshake retains its own request/response deadlines.

The `timeout` parameter applies to individual media reads and writes, not to the total streaming duration or the interval between incoming backchannel packets. Explicit backchannel sources (`#backchannel=1`) do not require format discovery or a startup handshake. A write failure stops an explicit backchannel process.

The process is stopped and reaped before reconnecting. Disabling forced termination with a negative `killtimeout` can leave a process running if it ignores the selected signal. RTSP sources use a separate local URL for each launch; stdout is not used.

```yaml
streams:
  stream: exec:ffmpeg -re -i /media/BigBuckBunny.mp4 -c copy -rtsp_transport tcp -f rtsp {output}
  picam_h264: exec:libcamera-vid -t 0 --inline -o -
  picam_mjpeg: exec:libcamera-vid -t 0 --codec mjpeg -o -
  pi5cam_h264: exec:libcamera-vid -t 0 --libav-format h264 -o -
  canon: exec:gphoto2 --capture-movie --stdout#killsignal=2#killtimeout=5
```

## Go2rtc as a source

Another go2rtc process can be used as an exec source without a local RTSP server or a separate config file. Use a two-way audio source for the `speaker` examples:

```yaml
streams:
  camera: exec:go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o cam
  two_way: exec:go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o cam?video&audio&speaker
  speaker: exec:go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o cam?speaker
  speaker_pcma: exec:go2rtc -c streams.cam=rtsp://192.168.1.123/stream -o cam?speaker#audio=pcma/8000
```

The child writes NUT to stdout. With `speaker`, it announces a reverse NUT channel on stdin using container metadata. The parent selects the reverse audio format with `#audio` (default `s16le/16000`). No `#backchannel=1` or FFmpeg is needed.

In speaker-only mode, stdout contains a metadata-only NUT header and is then closed. This header is intended for go2rtc, not FFmpeg. See [Output](../app/README.md#output) for command-line playback and two-way audio examples.

Speaker-only sources have no streaming stdout read timeout. A regular stdin write error closes only the reverse channel of a duplex source; a write timeout still stops the process. For other pipe sources without an explicit input, stdin is closed after probing. Use `#backchannel=0` for commands that need EOF on stdin before writing stdout.

## Logging

```yaml
log:
  exec: trace
```

- `debug` - command arguments and startup time
- `trace` - also logs the application's stderr output as it is received

By default, the exec module inherits `log.level` (`info` by default). The last 4 KiB of stderr are retained regardless of the log level and can be included in error messages.

The application's own verbosity is controlled by its command-line arguments. For `ffmpeg:` sources, see [FFmpeg logging](../ffmpeg/README.md#logging).

## Backchannel

Explicit backchannels (`#backchannel=1`) write audio to stdin:

| Format | Default audio | Container header |
| --- | --- | --- |
| `nut` (default) | Original audio format | Yes |
| `wav` | Automatically selected PCM or G.711 | Yes |
| `pcm` | `s16le/16000` | No |

NUT preserves the original audio format when supported by the muxer, including PCM, G.711, G.722, AAC and Opus. The first attached track determines the NUT stream format for the lifetime of the pipe. Subsequent tracks must be compatible with that format.

Use `#audio` to request a specific audio format. Transcoding is performed when supported. For WAV and raw PCM, `#audio=s16le` preserves the input sample rate and channel count. Use `#audio=s16le/22050` for a fixed rate (mono), or `#audio=s16le//1` for mono at the input rate. Raw audio consumers must know the resulting format.

**Migration:** the default backchannel format has changed from PCM to NUT. Commands expecting WAV must set `#format=wav`, and commands expecting raw audio must set `#format=pcm`.

- You can check audio card names in the **Go2rtc > WebUI > Add**
- You can specify multiple backchannel lines with different codecs

```yaml
streams:
  play_nut: exec:ffplay -nodisp -i -#backchannel=1
  play_nut16k: exec:ffplay -nodisp -i -#backchannel=1#audio=s16le/16000
  play_wav: exec:ffplay -nodisp -i -#backchannel=1#format=wav
  play_wav48k: exec:ffplay -nodisp -i -#backchannel=1#format=wav#audio=s16le/48000
  play_pcma: exec:ffplay -fflags nobuffer -f alaw -ar 8000 -i -#backchannel=1#format=pcm#audio=alaw/8000
  play_pcm48k: exec:ffplay -fflags nobuffer -f s16be -ar 48000 -i -#backchannel=1#format=pcm#audio=s16be/48000
  two_way_audio_win:
    - exec:ffmpeg -hide_banner -f dshow -i "audio=Microphone (High Definition Audio Device)" -c pcm_s16le -ar 16000 -ac 1 -f wav -
    - exec:ffplay -nodisp -i -#backchannel=1
```

## Transcoding two-way audio

go2rtc tries direct audio and native conversion first. For a camera that requires a codec such as AAC-ELD, you can configure a local encoder. No encoder is probed or launched by default.

```yaml
transcode:
  doorbell_eld: /path/to/encoder#output=eld/16000/1
```

- The executable reads signed 16-bit little-endian PCM at 16 kHz, mono, from stdin by default. go2rtc can decode a G.722 microphone to that format. Use `#audio=` to specify another input format.
- Write one audio stream in a NUT container to stdout. Set `#output=` to the codec, sample rate and channels the camera accepts. AAC-ELD requires 480-sample frames. Send diagnostics to stderr.
- The command comes from local configuration and respects `exec.allow_paths`. The stream starts the process on microphone attachment and stops it when no longer needed.

See the [HomeKit example](../homekit/README.md#two-way-audio).
