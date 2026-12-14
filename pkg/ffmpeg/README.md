# FFmpeg

Helpers for building FFmpeg command lines, detecting FFmpeg versions and reporting codec metadata.

## Codec metadata

`CodecInfo` returns a subset of FFprobe's stream JSON (`ffprobe -show_streams -of json`) for the go2rtc API. It uses codec parameters and existing parsers, without running FFprobe or analyzing media packets.

| Field | H264 | H265 | Other video | AAC | Other audio |
| --- | :---: | :---: | :---: | :---: | :---: |
| `codec_name` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `codec_type` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `profile` | ✓ | ✓ | — | ✓ | — |
| `level` | ✓ | ✓ | — | — | — |
| `width`, `height` | ✓ | ✓ | — | — | — |
| `pix_fmt` | ✓ | — | — | — | — |
| `sample_rate` | — | — | — | ✓ | ✓ |
| `channels` | — | — | — | ✓ | ✓ |

Fields are included when the required metadata is available. Unknown codec names are preserved. H264/H265 metadata comes from SPS, and the AAC profile comes from AudioSpecificConfig (or the legacy ELD codec name).

As in FFprobe, `sample_rate` is a JSON string. G.722 is reported as `adpcm_g722` with its audio sample rate rather than its RTP clock rate. AAC-ELD is reported as `aac` with profile `ELD`. Audio parameters describe the configured format; AAC SBR/PS and other bitstream-dependent properties are not detected.
