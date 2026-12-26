# FFmpeg

You can get any stream, file or device via FFmpeg and push it to go2rtc. The app will automatically start FFmpeg with the proper arguments when someone starts watching the stream.

Only FFmpeg version 5.0 and newer is supported.

- FFmpeg preinstalled for **Docker** and **Home Assistant add-on** users
- **Home Assistant add-on** users can target files from [/media](https://www.home-assistant.io/more-info/local-media/setup-media/) folder

## Configuration

Format: `ffmpeg:{input}#{param1}#{param2}#{param3}`. Examples:

```yaml
streams:
  # [FILE] all tracks will be copied without transcoding codecs
  file1: ffmpeg:/media/BigBuckBunny.mp4

  # [FILE] video will be transcoded to H264, audio will be skipped
  file2: ffmpeg:/media/BigBuckBunny.mp4#video=h264

  # [FILE] video will be copied, audio will be transcoded to PCMU
  file3: ffmpeg:/media/BigBuckBunny.mp4#video=copy#audio=pcmu

  # [HLS] video will be copied, audio will be skipped
  hls: ffmpeg:https://devstreaming-cdn.apple.com/videos/streaming/examples/bipbop_16x9/gear5/prog_index.m3u8#video=copy

  # [MJPEG] video will be transcoded to H264
  mjpeg: ffmpeg:http://185.97.122.128/cgi-bin/faststream.jpg#video=h264

  # [RTSP] video with rotation, should be transcoded, so select H264
  rotate: ffmpeg:rtsp://12345678@192.168.1.123/av_stream/ch0#video=h264#rotate=90
```

All transcoding formats have [built-in templates](ffmpeg.go): `h264`, `h265`, `opus`, `pcmu`, `pcmu/16000`, `pcmu/48000`, `pcma`, `pcma/16000`, `pcma/48000`, `g722`, `aac`, `aac/16000`.

But you can override them via YAML config. You can also add your own formats to the config and use them with source params.

```yaml
ffmpeg:
  bin: ffmpeg  # path to ffmpeg binary
  global: "-hide_banner"
  output: "-f nut -write_index 0 -"  # default output template
  timeout: 5  # default timeout in seconds for rtsp inputs
  h264: "-codec:v libx264 -g:v 30 -preset:v superfast -tune:v zerolatency -profile:v main -level:v 4.1"
  mycodec: "-any args that supported by ffmpeg..."
  input/myinput: "-fflags nobuffer -flags low_delay -timeout {timeout} -i {input}"
  raw/myraw: "-ss 00:00:20"
  output/myoutput: "-f mpegts -"
```

- You can use go2rtc stream name as ffmpeg input (ex. `ffmpeg:camera1#video=h264`). Named streams use NUT over stdin by default. Use `#input=rtsp` for the previous RTSP input, including codecs not yet supported by the NUT muxer, or `#input=nut` to select NUT explicitly. Use `#input=rtsp` with RTSP query parameters (`#query`). Other input templates continue to use an RTSP URL. Input and output are independent: both NUT and RTSP outputs work with either input.
- You can use `video` and `audio` params multiple times (ex. `#video=copy#audio=copy#audio=pcmu`)
- Use `volume` with an audio preset to multiply the signal amplitude by a nonnegative number. For example, `#audio=opus#volume=2` doubles it and `#audio=aac#volume=0.5` halves it. Copied tracks stay unchanged.
- You can use `rotate` param with `90`, `180`, `270` or `-90` values, important with transcoding (ex. `#video=h264#rotate=90`)
- You can use `width` and/or `height` params, important with transcoding (ex. `#video=h264#width=1280`)
- You can use `drawtext` to add a timestamp (ex. `drawtext=x=2:y=2:fontsize=12:fontcolor=white:box=1:boxcolor=black`)
    - This will greatly increase the CPU of the server, even with hardware acceleration
- You can use `timeout` param to set RTSP input timeout in seconds (ex. `#timeout=10`)
- You can use `raw` param for any additional FFmpeg arguments (ex. `#raw=-vf transpose=1`)
- You can use `input` param to override default input template (ex. `#input=rtsp/udp` will change RTSP transport from TCP to UDP+TCP)
    - You can use raw input value (ex. `#input=-timeout {timeout} -i {input}`)
    - You can add your own input templates
- You can use `output` param to override the default output template (see [Output formats](#output-formats))

For `input`, `output`, `raw` and `drawtext` params, templates with the corresponding prefix (ex. `output/myoutput`) take precedence over unprefixed templates. Existing unprefixed template names are still supported.

Read more about [hardware acceleration](hardware/README.md).

**PS.** It is recommended to check the available hardware in the WebUI add page.

## Output formats

By default, FFmpeg sends all streams to go2rtc through a pipe using the NUT container (`-f nut -write_index 0 -`). You can change the default via `ffmpeg.output` in YAML or select another output for an individual source with the `output` param.

Built-in output templates:

| Param | Output |
| --- | --- |
| `#output=nut` | NUT pipe (default) |
| `#output=rtsp` | RTSP over TCP (requires the RTSP server) |
| `#output=mjpeg` | Raw MJPEG |
| `#output=raw` | YUV4MPEG pipe |
| `#output=aac` | AAC in ADTS format |
| `#output=wav` | WAV |

You can also use custom templates (ex. `#output=myoutput` with `output/myoutput` from the configuration above) or specify raw FFmpeg output arguments (ex. `#output=-f mpegts -`). The selected format must be supported by go2rtc and compatible with the selected codecs.

```yaml
streams:
  # Use RTSP instead of NUT for this source
  camera: ffmpeg:rtsp://192.168.1.123/stream#video=copy#audio=copy#output=rtsp

  # Use the raw MJPEG pipe instead of NUT
  mjpeg: ffmpeg:/media/BigBuckBunny.mp4#video=mjpeg#output=mjpeg
```

The `output/rtsp` template uses `{output}`, which is replaced with the local RTSP publishing URL. Pipe output templates must send media to stdout (`-`). The `output/mjpeg` template is also used for JPEG snapshots.

## Logging

FFmpeg and go2rtc have separate log levels. To troubleshoot FFmpeg sources:

```yaml
log:
  ffmpeg: debug
  exec: trace
```

- `log.ffmpeg` - sets the FFmpeg `-v` (loglevel) argument for `ffmpeg:` sources and the go2rtc FFmpeg module log level. The default FFmpeg log level is `error`. Use `warn` for warnings, `info` for stream and codec information, or `debug` / `trace` for more details.
- `log.exec` - set to `debug` to see the generated command arguments and startup time, or `trace` to also see FFmpeg stderr output in the go2rtc log.

Even without `exec: trace`, the last 4 KiB of stderr are retained for error diagnostics. For sources using `exec:ffmpeg` directly, set FFmpeg's log level in the command itself (e.g. `-v debug`).

See also [Exec logging](../exec/README.md#logging).
