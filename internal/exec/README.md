# Exec

Exec source can run any external application and expect data from it. Two transports are supported - **pipe** ([`new in v1.5.0`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.5.0)) and **RTSP**.

If you want to use **RTSP** transport, the command must contain the `{output}` argument in any place. On launch, it will be replaced by the local address of the RTSP server.

**pipe** reads data from app stdout in different formats: **MJPEG**, **H.264/H.265 bitstream**, **MPEG-TS**. Backchannel writes WAV by default, or raw audio to app stdin.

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
- `format` - backchannel format (`wav` by default, `pcm` for raw audio)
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

WAV sends a streaming header with the negotiated audio codec, sample rate and channel count, followed by the audio payload. No input sample rate or raw codec needs to be specified in FFplay. The default supports mono PCML, PCMA and PCMU at common sample rates. Use `#audio=s16le/22050` to request a specific WAV format.

**Migration:** commands expecting raw audio must explicitly set `#format=pcm`, even when `#audio` is specified. The default raw format remains s16le/16000.

- You can check audio card names in the **Go2rtc > WebUI > Add**
- You can specify multiple backchannel lines with different codecs

```yaml
streams:
  play_wav: exec:ffplay -nodisp -i -#backchannel=1
  play_wav48k: exec:ffplay -nodisp -i -#backchannel=1#audio=s16le/48000
  play_pcma: exec:ffplay -fflags nobuffer -f alaw -ar 8000 -i -#backchannel=1#format=pcm#audio=alaw/8000
  play_pcm48k: exec:ffplay -fflags nobuffer -f s16be -ar 48000 -i -#backchannel=1#format=pcm#audio=s16be/48000
  two_way_audio_win:
    - exec:ffmpeg -hide_banner -f dshow -i "audio=Microphone (High Definition Audio Device)" -c pcm_s16le -ar 16000 -ac 1 -f wav -
    - exec:ffplay -nodisp -i -#backchannel=1
```

## Transcoding two-way audio

Some cameras take two-way audio only in a codec browsers can't send, e.g. AAC, or AAC-ELD for HomeKit doorbells. A transcoder sends the microphone through any encoder and plays the encoder's output to the camera. Transcoders are named in the config (only the config can name a program) and used automatically: when no source of a stream takes the microphone's codec, go2rtc uses a transcoder whose output codec one of the stream's sources takes.

```yaml
transcode:
  aac: ffmpeg -f s16le -ar 16000 -ac 1 -i - -c:a aac -f adts -#audio=pcml/16000#output=aac/16000

streams:
  doorbell: rtsp://192.168.1.123/stream1  # a camera that takes AAC
```

- `audio` is the encoder's input on stdin (default `pcml/16000`). With PCM input, microphones in `PCMA` or `PCMU` are converted to it.
- `output` is the codec the encoder writes; a source must take it.
- The encoder writes any format the pipe reads to stdout, e.g. ADTS for AAC, or LOAS for AAC-ELD, which ADTS can't carry (`ffmpeg ... -f latm -`).
- Streams need no change, so this also works for streams added through the API.

The [ffmpeg](../ffmpeg/README.md) module adds built-in transcoders, tried after the ones in the config: **AAC** with FFmpeg's own encoder (any FFmpeg), and **AAC-ELD** if the configured FFmpeg has the `libfdk_aac` encoder. So cameras that take AAC need no config at all.
