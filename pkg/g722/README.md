# G.722

Pure Go implementation of the ITU-T G.722 audio codec.

- 64 kbit/s, 16 kHz, mono
- No external dependencies or CGO
- Zero allocations during encoding and decoding
- Bit-exact compatibility with FFmpeg on tested vectors

## Usage

```go
var encoder g722.Encoder
var decoder g722.Decoder

var pcm [320]int16
var encoded [160]byte

encoder.Encode(encoded[:], pcm[:])
decoder.Decode(pcm[:], encoded[:])
```

Use a separate encoder and decoder for each stream.

## License

Based on the original G.722 implementation by Steve Underwood (2005), derived from the Carnegie Mellon University implementation (1993).

See [original source](https://github.com/asterisk/asterisk/tree/ba716659248f262ac2b45d16db686117f18f72ec/codecs/g722) and [LICENSE](LICENSE).