# Opus

## Decoder test vectors

The RFC 8251 test vectors are distributed separately from the source code:

```sh
curl -LO https://opus-codec.org/docs/opus_testvectors-rfc8251.tar.gz
tar -xzf opus_testvectors-rfc8251.tar.gz
OPUS_TEST_VECTORS="$PWD/opus_newvectors" go test ./pkg/opus -run '^TestOpusConformanceRanges$' -count=1 -v
```

The test reads all 12 `.bit` streams, preserving decoder state within each stream, and compares the final range of every decoded packet. It reports the first failed packet in each stream. Missing files are errors when the environment variable is set. Without it, the external test is skipped and the regular regression tests still run.

This is an entropy decoding check, not a full RFC conformance test. PCM conformance requires a fixed output sampling rate and channel count and comparison against the `.dec` reference files using libopus `opus_compare`. The current native PCM API can change its output format between packets; PLC and FEC recovery are not implemented.
