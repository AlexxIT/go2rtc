# AAC

## Native AAC-LC decoder

Pure Go decoding of raw AAC-LC access units (Audio Object Type 2), with 1024 samples per channel, mono or stereo, and all 13 standard sample rates from 7350 to 96000 Hz. The decoder supports long/short window sequences, sine/KBD windows, Huffman coding, TNS, PNS, pulse data and mid/side and intensity stereo.

```go
dec, err := aac.NewDecoder(config) // MPEG-4 AudioSpecificConfig
if err != nil {
    return err
}
pcm, err := dec.Decode(dst[:0], accessUnit) // interleaved signed 16-bit PCM
```

A decoder retains overlap and noise state across frames. Use one decoder per stream; call `Reset` after a discontinuity. The decoder is not safe for concurrent use. Unsupported features include PCE/channel configuration zero, coupling channels, 960-sample frames, SBR, PS, AAC Main, LD and ELD.

The implementation is based on JAAD revision 157 (see [LICENSE.jaad](LICENSE.jaad)). It uses classical AAC-LC tools rather than newer AAC extensions. Many fundamental AAC patents have expired, but this is not a guarantee of patent freedom in every jurisdiction. See [Via Licensing Alliance](https://www.via-la.com/aac/) for the AAC licensing program.

Unit tests use synthetic access units and reference PCM, without requiring FFmpeg. The external decoder comparison runs in the integration suite.

## Native AAC-LC encoder

Pure Go encoding of interleaved signed 16-bit PCM into raw AAC-LC access units. Intended for camera audio, speech and continuous live streams. Supports mono/stereo, all 13 standard sample rates and 1024 samples per channel. Uses sine windows, all four window sequences, classical band-energy based quantization, Huffman coding and mid/side stereo. No TNS/PNS encoding, intensity stereo, pulse coding, bit reservoir, exact CBR, 960-sample frames, PCE, multichannel or newer AAC profiles.

```go
enc, err := aac.NewEncoder(16000, 1, 32000) // sample rate, channels, total bitrate
if err != nil {
    return err
}
config := enc.Config() // MPEG-4 AudioSpecificConfig
au, err := enc.Encode(dst[:0], pcm) // exactly enc.FrameSize()*enc.Channels() samples
```

The encoder appends an access unit to `dst` and retains one frame of PCM history. It introduces 1024 samples of delay per channel (64 ms at 16 kHz, about 21 ms at 48 kHz). Discard the first decoded frame when aligning an offline recording and encode one additional zero frame to drain the delayed audio. Use a separate encoder for each stream; call `Reset` after discontinuities. The encoder is not safe for concurrent use.

The bitrate is an upper bound on the cumulative raw AAC payload rate, not a promise of constant frame size or a guarantee of audio quality. The minimum accepted target is 8000 bit/s; the maximum is 6144 bits per channel per frame. For camera speech, start at 16000 bit/s for 8 kHz mono, 32000 bit/s for 16 kHz mono, and 64000 bit/s for 48 kHz mono. Use twice these values for stereo. ADTS/RTP/container overhead is separate. Extremely low bitrates may remove most spectral data.

## AAC-LD and AAC-ELD

| Codec   | Rate  | QuickTime | ffmpeg | VLC |
|---------|-------|-----------|--------|-----|
| AAC-LD  | 8000  | yes       | no     | no  |
| AAC-LD  | 16000 | yes       | no     | no  |
| AAC-LD  | 22050 | yes       | yes    | no  |
| AAC-LD  | 24000 | yes       | yes    | no  |
| AAC-LD  | 32000 | yes       | yes    | no  |
| AAC-ELD | 8000  | yes       | no     | no  |
| AAC-ELD | 16000 | yes       | no     | no  |
| AAC-ELD | 22050 | yes       | yes    | yes |
| AAC-ELD | 24000 | yes       | yes    | yes |
| AAC-ELD | 32000 | yes       | yes    | yes |

## Useful links

- [4.6.20 Enhanced Low Delay Codec](https://csclub.uwaterloo.ca/~ehashman/ISO14496-3-2009.pdf)
- https://stackoverflow.com/questions/40014508/aac-adts-for-aacobject-eld-packets
- https://code.videolan.org/videolan/vlc/-/blob/master/modules/packetizer/mpeg4audio.c
