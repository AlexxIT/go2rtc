# Audio transcoding

Automatic audio codec matching with native Go transcoding, without FFmpeg. The `transcode` package selects the source and destination codecs and performs the conversion. The destination keeps its negotiated codec and RTP payload type.

## Examples

Camera audio to a WebRTC browser:

```text
RTSP camera (PCML/16000) -> go2rtc -> WebRTC browser (G722/8000)
RTSP camera (PCML/8000)  -> go2rtc -> WebRTC browser (PCMA/8000)
RTSP camera (G722/8000)  -> go2rtc -> WebRTC browser (G722/8000)  [copy]
RTSP camera (AAC/16000)  -> go2rtc -> WebRTC browser (G722/8000)
```

The first example assumes the browser offers G.722 and G.711. G.722 preserves the 16 kHz sample rate. In the second example, G.711 preserves the 8 kHz rate.

Two-way audio (backchannel):

```text
WebRTC microphone (G722/8000) -> go2rtc -> RTSP camera speaker (PCML/16000)
WebRTC microphone (PCMA/8000) -> go2rtc -> RTSP camera speaker (G722/8000)
WebRTC microphone (G722/8000) -> go2rtc -> RTSP camera speaker (PCMU/8000)
WebRTC microphone (G722/8000) -> go2rtc -> RTSP camera speaker (AAC/16000)
```

Camera audio to MSE (fragmented MP4):

```text
RTSP camera (PCML/16000) -> go2rtc -> MSE browser (FLAC/16000)
RTSP camera (G722/8000)  -> go2rtc -> MSE browser (FLAC/16000)
RTSP camera (PCMA/8000)  -> go2rtc -> MSE browser (FLAC/8000)
RTSP camera (AAC/16000)  -> go2rtc -> MSE browser (AAC/16000)  [copy]
RTSP camera (AAC/48000/2) -> go2rtc -> MSE browser (FLAC/48000/2)
RTSP camera (PCML/16000) -> go2rtc -> MP4 player (AAC/16000)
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
| AAC | AAC-LC | Sample rate | Sample rate |
| Opus | SILK/CELT/Hybrid decoding, CELT encoding | 48000 | 48000 |
| FLAC | Verbatim FLAC, output only | Sample rate | Sample rate |

PCM, G.711 and G.722 can be converted in either direction, including changes in sample rate, byte order and channel count. Native conversion supports PCM and G.711 rates from 7350 to 96000 Hz and up to two channels. Stereo resampling preserves both channels. Identical formats can be copied.

G.722 uses an 8 kHz RTP clock with 16 kHz audio samples. Matching uses the actual sample rate, not the RTP clock rate, when ranking conversions.

An unspecified FLAC sample rate requests the built-in FLAC encoder. The output format is derived from the source. G.722 and AAC-LC are decoded to PCM before FLAC encoding. PCM and G.711 use the direct FLAC encoder. The verbatim FLAC encoder supports 8000, 16000, 22050, 24000, 32000, 44100, 48000 and 96000 Hz, preserving mono or stereo without changing the sample rate. Native FLAC is not decoded by this package.

AAC-LC decoding supports mono/stereo, all 13 standard sample rates and 1024-sample access units (raw or complete AAC-hbr RTP AUs). Other AAC profiles and unsupported RTP configurations are not transcoded. Copy-compatible AAC and Opus still pass through unchanged. AAC-LC encoding is available via `Handler` for raw output (MP4/MSE) and AAC-hbr RTP output (RTSP backchannel). `OutputCodec` resolves both automatic AAC and FLAC requests to their concrete output formats. An unspecified AAC output preserves the input sample rate and channel count when supported. The encoder targets two bits per sample per channel, and buffers complete 1024-sample frames. RTP output uses the negotiated sample rate, channel count and payload type. When a camera omits FMTP for AAC backchannel, the encoder assumes AAC-LC with standard AAC-hbr packetization. The decoder still requires a valid configuration.

Opus decoding supports SILK, CELT and Hybrid with fixed 48 kHz PCM output, mono or stereo. Encoding uses CELT, 20 ms frames and 16 kbit/s per channel for NB, 24 for WB and 32 for SWB/FB. For RTP encoding, the receiver FMTP parameters `stereo` (default 0), `maxplaybackrate` and `maxaveragebitrate` limit the channel count, bandwidth and total payload bitrate. The widest CELT bandwidth within the playback limit is used (FB covers 20 kHz). The bitrate is rounded down to whole bytes per packet when limited. Mono sources remain mono; the advertised RTP format is unchanged. Raw encoding preserves the requested channel count and ignores RTP FMTP. Copy-compatible Opus streams are not reencoded to enforce these preferences. `Handler` accepts complete Opus packets and emits complete packets with 960 RTP ticks per frame. `Bytes` also supports Opus input, but not Opus output. For RTP input, `Handler` conceals sequence gaps of up to 120 ms using the timestamp difference and the fixed decoder's loss concealment. Duplicate and late packets are dropped; timestamp-only DTX gaps and larger or implausible gaps are not concealed. Recovery happens on the next received packet, not on a timer. Raw input, `Bytes` and passthrough are unchanged. For a single missing packet, mono or stereo SILK or Hybrid LBRR is used when available; other losses use native SILK, Hybrid or CELT PLC where supported, otherwise PCM PLC. For multi-frame packets, LBRR in the first frame of the received packet recovers the last missing frame; earlier frames use PLC. Hybrid recovery conceals the CELT high band with spectral noise. Partial masks in either channel use native SILK excitation PLC for missing internal frames, reusing the previous stereo predictor when mid redundancy is absent. Standalone CELT uses native LPC pitch PLC for periodic audio and spectral noise PLC otherwise, with prolonged losses switching to noise. Negotiation uses the nominal 48 kHz sample rate, not the bandwidth signaled by each Opus packet.

For concrete RTP destinations without FMTP, copying a known AAC configuration also requires supported AAC-LC. If both endpoints omit FMTP, legacy passthrough is preserved. An unspecified AAC output or a raw destination without FMTP remains a format filter and can accept other AAC profiles without reencoding.

## Codec selection priorities

`MatchMedia` evaluates compatible codec pairs within the two media being matched. A wildcard copy or a copy of a format without a native decoder wins immediately. Otherwise the highest score wins. Unsupported pairs score zero, and automatic output formats are resolved before scoring.

```text
score = 16 * min(source sample rate, destination sample rate) + bonuses
```

| Bonus | Points |
| --- | ---: |
| Copy without reencoding | 12 |
| Encode to PCM or FLAC | 8 |
| Encode to G.711 or G.722 | 4 |
| Encode to AAC-LC or Opus | 0 |
| Same sample rate | 2 |
| Same channel count | 1 |

The first four bonuses are mutually exclusive. The maximum combined bonus is 15, so preserved sample rate always takes precedence. Upsampling cannot increase the preserved rate. The first matching pair in advertised order wins when scores are equal.

Example scores for mono audio (source rows, destination columns):

| Source / Destination | PCM/16000 | G722/8000 | PCMA/8000 | FLAC (auto) |
| --- | ---: | ---: | ---: | ---: |
| PCM/16000 | 256015 | 256007 | 128005 | 256011 |
| G722/8000 | 256011 | 256015 | 128005 | 256011 |
| PCMA/8000 | 128009 | 128005 | 128015 | 128011 |
| AAC-LC/16000 | 256011 | 256007 | 128005 | 256011 |

Examples of competing codecs:

| Source codecs | Destination codecs | Selected conversion | Why |
| --- | --- | --- | --- |
| PCM/16000 | PCMA/8000, G722/8000 | PCM -> G722 | Preserve the 16 kHz sample rate |
| G722/8000 | PCMA/16000, PCM/16000 | G722 -> PCM | Avoid additional lossy encoding |
| PCMA/8000, G722/8000 | FLAC | G722 -> FLAC | Preserve the higher sample rate |
| PCM/16000, G722/8000 | FLAC | PCM -> FLAC | Equal scores; first source wins |
| PCM/16000, AAC/16000 | FLAC, AAC | AAC -> AAC | Wildcard copy wins |
| G722/8000, PCMA/8000 | PCMA/8000 | PCMA -> PCMA | Equal preserved rate; prefer copy |
| PCMU/8000, G722/8000 | PCMU/8000, PCM/48000, PCM/16000 | G722 -> PCM/16000 | Preserve 16 kHz without resampling |
| PCMU/8000, G722/8000 | AAC/8000, AAC/48000, AAC/16000 | G722 -> AAC/16000 | Preserve 16 kHz without resampling |

The score is a negotiation heuristic, not a measure of perceived quality. It does not account for bitrate, actual signal bandwidth, encoder quality or latency.

## Integration

Only an audio destination (`sendonly` media) with `AllowTranscode` enabled can request a conversion. Incoming media retain their original codecs. The flag is a local capability, not part of SDP.

- WebRTC: outgoing audio, including backchannel.
- RTSP: camera backchannel, including separate RTSP sessions and AAC-LC encoding when negotiated by the camera.
- MP4/MSE: PCM, G.711, G.722 or AAC-LC to FLAC or AAC-LC when requested. For the same preserved sample rate, FLAC encoding is preferred over AAC encoding.
- PCM and Wyoming: audio backchannel to the requested PCM format.
- Tuya: conversion to the negotiated camera speaker format.

`MatchCodec` uses the same priorities when a source codec is already selected, for example when restoring an RTSP backchannel after reconnect.

See [match_test.go](match_test.go) for codec negotiation and priority tests. The conversion uses [pkg/pcm](../pcm) for sample processing, [pkg/g722](../g722) for G.722, [pkg/aac](../aac) for AAC-LC encoding and decoding and [pkg/flac](../flac) for verbatim FLAC encoding.

## Pipeline

`decoder.go` decodes all input codecs to interleaved `[]int16`, `filter.go` converts channels and sample rate, and `encoder.go` encodes all output codecs. Each encoder emits zero or more payloads with their durations in RTP clock ticks, allowing AAC to buffer complete frames. `converter.go` connects those stages; `handlers.go` handles RTP packetization, sequence numbers, timestamps and the negotiated RTP payload type. G.722 passthrough and direct PCM/G.711 to FLAC bypass unnecessary sample processing.
