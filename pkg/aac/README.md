# AAC

Native AAC-LC (Audio Object Type 2) encoder and decoder in pure Go, designed for camera audio, speech and live streaming without FFmpeg. Both support mono and stereo, all 13 standard sample rates (7350–96000 Hz) and 1024 samples per channel.

## Supported tools

| Tool | Decoder | Encoder |
| --- | --- | --- |
| MDCT / IMDCT | Yes | Yes |
| Long/short windows and transitions | Yes | Yes |
| Sine windows | Yes | Yes |
| KBD windows | Yes | No |
| Huffman coding and spectral quantization | Yes | Yes |
| Mid/side stereo | Yes | Yes |
| Intensity stereo | Yes | No |
| Temporal Noise Shaping (TNS) | Yes | No |
| Perceptual Noise Substitution (PNS) | Yes | No |
| Pulse data | Yes | No |

The encoder uses simple band-energy based quantization and a target bitrate ceiling. TNS, PNS, intensity stereo, pulse coding, KBD windows, bit reservoir and exact CBR are omitted from the encoder to keep it simple; they are not essential for the intended camera use cases. The decoder retains the spectral tools needed to handle existing AAC-LC streams.

Multichannel audio, Program Config Elements (PCE), coupling channels, 960-sample frames and AAC Main are outside the current scope because they are not priorities for camera audio.

## API

```go
dec, err := aac.NewDecoder(config)
if err != nil {
    return err
}
pcm, err := dec.Decode(dst[:0], accessUnit)
```

```go
enc, err := aac.NewEncoder(16000, 1, 32000) // sample rate, channels, total bitrate
if err != nil {
    return err
}
config := enc.Config()
au, err := enc.Encode(dst[:0], pcm)
```

The codec uses MPEG-4 AudioSpecificConfig, raw AAC access units and interleaved signed 16-bit PCM. The encoder expects exactly `FrameSize()*Channels()` samples per call. Reuse output buffers and use a separate encoder or decoder per stream. Call `Reset` after a discontinuity. Neither is safe for concurrent use.

The encoder has one frame of delay. Encode one additional zero frame to drain delayed audio at the end of a recording. The target bitrate limits the raw AAC payload rate; frame sizes may vary. Suggested mono bitrates for camera speech: 16 kbit/s at 8 kHz, 32 kbit/s at 16 kHz and 64 kbit/s at 48 kHz.

## Patents and licensing

The decoder is based on public-domain JAAD (see [LICENSE.jaad](LICENSE.jaad)). The encoder uses classical AAC coding techniques. Many fundamental AAC patents have expired; Fedora's [fdk-aac-free review](https://bugzilla.redhat.com/show_bug.cgi?id=1501522) is a useful reference for the classical tools, but applies to that implementation only.

Modern encoding optimizations, SBR, PS and USAC are intentionally excluded to avoid additional patent risks. Native AAC-LD and AAC-ELD are deferred pending a separate patent review, including the low-delay filterbank used by AAC-ELD.

This limits patent exposure but does not establish patent freedom. The [AAC patent licensing program](https://www.via-la.com/aac/) remains relevant.
