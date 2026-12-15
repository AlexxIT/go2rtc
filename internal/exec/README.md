# Exec

Exec source can run any external application and expect data from it. Two transports are supported - **pipe** ([`new in v1.5.0`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.5.0)) and **RTSP**.

If you want to use **RTSP** transport, the command must contain the `{output}` argument in any place. On launch, it will be replaced by the local address of the RTSP server.

**pipe** reads data from app stdout in different formats: **MJPEG**, **H.264/H.265 bitstream**, **MPEG-TS**, **NUT**. Explicit backchannel sources (`#backchannel=1`) write NUT, WAV or raw audio to app stdin. NUT sources can also announce a reverse audio channel in container metadata.

The source can be used with:

- [FFmpeg](https://ffmpeg.org/) - go2rtc ffmpeg source is just a shortcut to exec source
- [FFplay](https://ffmpeg.org/ffplay.html) - play audio on your server
- [GStreamer](https://gstreamer.freedesktop.org/)
- [Raspberry Pi Cameras](https://www.raspberrypi.com/documentation/computers/camera_software.html)
- any of your own software

## Configuration

Exec commands support parameters (format: `exec:{command}#{param1}#{param2}`):

- `killsignal` - signal which will be sent to stop the process (numeric form)
- `killtimeout` - time in seconds for forced termination with sigkill
- `backchannel` - enable backchannel for two-way audio
- `format` - backchannel format (`nut` by default, `wav` for WAV, `pcm` for raw audio)
- `starttimeout` - startup timeout (default 30 seconds for pipe and RTSP sources)
- `timeout` - streaming read or backchannel write timeout (default 5 seconds)

`starttimeout`, `timeout` and `killtimeout` accept seconds or Go duration strings (e.g. `500ms`, `5s`). Missing, invalid or zero values select the defaults; negative values disable the corresponding timeout.

For pipe sources, `starttimeout` covers format probing and `timeout` applies to each read from stdout, excluding reads served by the buffer. For RTSP sources, `starttimeout` covers waiting for the publisher to complete its handshake, and `timeout` applies to reading RTSP messages and interleaved media after the handshake. The RTSP handshake itself retains its own request/response deadlines. For backchannel sources, the process starts when the producer is opened, before track negotiation. An unused producer is stopped by streams. There is no format probe or startup handshake, so `starttimeout` does not apply. `timeout` bounds each write to stdin, not the time between incoming audio packets. A write failure stops the process.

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

Another go2rtc process can be used as an exec source without an RTSP server:

```yaml
streams:
  camera: exec:go2rtc -c camera.yaml -o camera1?video&audio&speaker
  speaker: exec:go2rtc -c camera.yaml -o camera1?speaker
```

The child writes NUT to stdout. With `speaker`, an empty metadata tag announces a reverse NUT channel on stdin. The parent selects the audio format with `#audio`, defaulting to `s16le/16000`. In speaker-only mode stdout contains a metadata-only NUT header and is then closed. This header is intended for go2rtc, not FFmpeg. No `#backchannel=1` or FFmpeg is needed.

Audio can also be sent directly to a camera:

```bash
ffmpeg -re -i sound.mp3 -c:a pcm_s16le -ar 16000 -ac 1 -f nut pipe:1 | go2rtc -c camera.yaml -o 'camera1?speaker' > /dev/null
```

For automatic backchannel, `starttimeout` includes NUT metadata discovery and `timeout` bounds each stdin write. Speaker-only sources have no streaming stdout read timeout. A regular stdin write error closes only the reverse channel of a duplex source; a write timeout still stops the process. For other pipe sources without an explicit input, stdin is closed after probing. Use `#backchannel=0` for commands that need EOF on stdin before writing stdout.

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

NUT is the default format for explicit backchannels (`#backchannel=1`). Without `#audio`, the input audio format is preserved for PCM, G.711, G.722, AAC and stereo Opus when supported by the NUT muxer. Unsupported input formats require an explicit `#audio` selection for transcoding. Use `#audio=s16le/16000` to request a fixed format. The first attached track determines the NUT stream format until the pipe is closed; subsequent tracks must be compatible with it.

WAV (`#format=wav`) sends a streaming header with the negotiated audio codec, sample rate and channel count, followed by the audio payload. No input sample rate or raw codec needs to be specified in FFplay. By default, PCML, PCMA and PCMU are copied with their original sample rate and channel count, or converted to a supported WAV codec if needed.

For WAV and raw PCM, `#audio=s16le` selects the codec while preserving the input sample rate and channel count. Use `#audio=s16le/22050` for a fixed rate (mono), or `#audio=s16le//1` for mono at the input rate. Transcoding is performed when supported. Raw audio consumers must know the resulting format.

**Migration:** commands expecting WAV must set `#format=wav`; commands expecting raw audio must set `#format=pcm`. The default raw format remains s16le/16000.

- You can check audio card names in the **Go2rtc > WebUI > Add**
- You can specify multiple backchannel lines with different codecs

```yaml
streams:
  play_nut: exec:ffplay -nodisp -i -#backchannel=1
  play_wav: exec:ffplay -nodisp -i -#backchannel=1#format=wav
  play_wav48k: exec:ffplay -nodisp -i -#backchannel=1#format=wav#audio=s16le/48000
  play_pcma: exec:ffplay -fflags nobuffer -f alaw -ar 8000 -i -#backchannel=1#format=pcm#audio=alaw/8000
  play_pcm48k: exec:ffplay -fflags nobuffer -f s16be -ar 48000 -i -#backchannel=1#format=pcm#audio=s16be/48000
  two_way_audio_win:
    - exec:ffmpeg -hide_banner -f dshow -i "audio=Microphone (High Definition Audio Device)" -c pcm_s16le -ar 16000 -ac 1 -f wav -
    - exec:ffplay -nodisp -i -#backchannel=1
```
