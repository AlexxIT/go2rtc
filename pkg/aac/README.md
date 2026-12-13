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

A decoder retains overlap and noise state across frames. Use one decoder per stream; call `Reset` after a discontinuity. The decoder is not safe for concurrent use. Unsupported features include PCE/channel configuration zero, coupling channels, 960-sample frames, SBR, PS, AAC Main, LD and ELD. This is a decoder only.

The implementation is based on JAAD revision 157 (see [LICENSE.jaad](LICENSE.jaad)). It uses classical AAC-LC tools rather than newer AAC extensions. Many fundamental AAC patents have expired, but this is not a guarantee of patent freedom in every jurisdiction. See [Via Licensing Alliance](https://www.via-la.com/aac/) for the AAC licensing program.

Unit tests use synthetic access units and reference PCM, without requiring FFmpeg. The external decoder comparison runs in the integration suite.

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
