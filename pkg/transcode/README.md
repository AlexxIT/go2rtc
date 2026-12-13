# Audio transcoding

Automatic audio codec matching with native Go transcoding, without FFmpeg. The `transcode` package selects the source and destination codecs and performs the conversion. The destination keeps its negotiated codec and RTP payload type.

## Examples

Camera audio to a WebRTC browser:

```text
RTSP camera (PCML/16000) -> go2rtc -> WebRTC browser (G722/8000)
RTSP camera (PCML/8000)  -> go2rtc -> WebRTC browser (PCMA/8000)
RTSP camera (G722/8000)  -> go2rtc -> WebRTC browser (G722/8000)  [copy]
```

The first example assumes the browser offers G.722 and G.711. G.722 preserves the 16 kHz sample rate. In the second example, G.711 preserves the 8 kHz rate.

Two-way audio (backchannel):

```text
WebRTC microphone (G722/8000) -> go2rtc -> RTSP camera speaker (PCML/16000)
WebRTC microphone (PCMA/8000) -> go2rtc -> RTSP camera speaker (G722/8000)
WebRTC microphone (G722/8000) -> go2rtc -> RTSP camera speaker (PCMU/8000)
```

Camera audio to MSE (fragmented MP4):

```text
RTSP camera (PCML/16000) -> go2rtc -> MSE browser (FLAC/16000)
RTSP camera (G722/8000)  -> go2rtc -> MSE browser (FLAC/16000)
RTSP camera (PCMA/8000)  -> go2rtc -> MSE browser (FLAC/8000)
RTSP camera (AAC/16000)  -> go2rtc -> MSE browser (AAC/16000)  [copy]
```

These are examples of negotiated formats, not fixed mappings. The result depends on the codecs advertised by both endpoints.

## Supported codecs

| Codec | Description | RTP clock rate | Audio sample rate |
| --- | --- | --- | --- |
| PCM | Signed 16-bit PCM, big-endian (s16be) | Sample rate | Sample rate |
| PCML | Signed 16-bit PCM, little-endian (s16le) | Sample rate | Sample rate |
| PCMA | G.711 A-law | Sample rate | Sample rate |
| PCMU | G.711 mu-law | Sample rate | Sample rate |
| G722 | G.722, 64 kbit/s, mono | 8000 | 16000 |
| FLAC | Verbatim FLAC, output only | Sample rate | Sample rate |

PCM, G.711 and G.722 can be converted in either direction, including changes in sample rate, byte order and channel count. Native conversion supports PCM and G.711 rates up to 48 kHz and up to two channels. Stereo channels are preserved when the sample rate is unchanged. Stereo-to-stereo resampling is not negotiated because the resampler operates on mono. Identical formats can be copied.

G.722 uses an 8 kHz RTP clock with 16 kHz audio samples. Matching uses the actual sample rate, not the RTP clock rate, when ranking conversions.

An unspecified FLAC sample rate requests the built-in FLAC encoder. The output format is derived from the source. G.722 is decoded to 16 kHz PCM before FLAC encoding. The FLAC encoder supports a fixed set of sample rates; its existing stereo workaround writes interleaved samples as mono at twice the input rate. Native FLAC is not decoded by this package.

AAC, Opus and other unsupported codecs can be copied when compatible, but cannot be transcoded by this package. Use FFmpeg for those conversions.

## Codec selection priorities

`MatchMedia` evaluates codec pairs within the two media being matched. The highest score wins:

| Score | Priority |
| ---: | --- |
| 5 | Copy-compatible codecs (no conversion) |
| 4 | Preserve sample width and sample rate |
| 3 | Preserve sample width, change sample rate |
| 2 | Change sample width, preserve sample rate |
| 1 | Other supported conversion |
| 0 | Incompatible codecs |

A supported conversion starts at 1 point, with 2 extra points for preserving sample width and 1 extra point for preserving the sample rate. Decoding G.722 into 16-bit PCM or FLAC also receives the sample-width bonus. Encoding to G.722 does not receive this bonus. The first matching pair in advertised order wins when scores are equal.

Example scores for mono audio (source rows, destination columns):

| Source / Destination | PCM/16000 | G722/8000 | PCMA/8000 | FLAC (auto) |
| --- | ---: | ---: | ---: | ---: |
| PCM/16000 | 5 | 2 | 1 | 4 |
| G722/8000 | 4 | 5 | 1 | 4 |
| PCMA/8000 | 1 | 1 | 5 | 2 |

Examples of competing codecs:

| Source codecs | Destination codecs | Selected conversion | Why |
| --- | --- | --- | --- |
| PCM/16000 | PCMA/8000, G722/8000 | PCM -> G722 | Preserve the 16 kHz sample rate |
| G722/8000 | PCMA/16000, PCM/16000 | G722 -> PCM | Prefer decoding to linear PCM |
| PCMA/8000, G722/8000 | FLAC | G722 -> FLAC | Prefer decoded 16-bit samples |
| PCM/16000, G722/8000 | FLAC | PCM -> FLAC | Equal scores; first source wins |
| PCM/16000, AAC/16000 | FLAC, AAC | AAC -> AAC | Copy wins over conversion |
| G722/8000, PCMA/8000 | PCMA/8000 | PCMA -> PCMA | Copy wins over conversion |

These scores rank conversions, not the absolute audio quality of codecs. They do not take bitrate or encoder quality into account.

## Integration

Only an audio destination (`sendonly` media) with `AllowTranscode` enabled can request a conversion. Incoming media retain their original codecs. The flag is a local capability, not part of SDP.

- WebRTC: outgoing audio, including backchannel.
- RTSP: camera backchannel, including separate RTSP sessions.
- MP4/MSE: PCM, G.711 or G.722 to FLAC when requested.
- PCM and Wyoming: audio backchannel to the requested PCM format.
- Tuya: conversion to the negotiated camera speaker format.

`MatchCodec` uses the same priorities when a source codec is already selected, for example when restoring an RTSP backchannel after reconnect.

See [audio_test.go](audio_test.go) for codec negotiation and priority tests. The conversion uses [pkg/pcm](../pcm) for sample processing, [pkg/g722](../g722) for G.722 and [pkg/flac](../flac) for verbatim FLAC encoding.
