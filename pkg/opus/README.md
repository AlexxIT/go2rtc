# Opus

## Decoder test vectors

The RFC 8251 test vectors are distributed separately from the source code:

```sh
curl -LO https://opus-codec.org/docs/opus_testvectors-rfc8251.tar.gz
tar -xzf opus_testvectors-rfc8251.tar.gz
OPUS_TEST_VECTORS="$PWD/opus_newvectors" go test ./pkg/opus -run '^TestOpusConformanceRanges$' -count=1 -v
```

The test reads all 12 `.bit` streams, preserving decoder state within each stream, and compares the final range of every decoded packet. It reports the first failed packet in each stream. Missing files are errors when the environment variable is set. Without it, the external test is skipped and the regular regression tests still run.

For PCM conformance, build `opus_compare` from the official [libopus source](https://github.com/xiph/opus) and run:

```sh
OPUS_TEST_VECTORS="$PWD/opus_newvectors" OPUS_COMPARE=/path/to/opus_compare go test ./pkg/opus -run '^TestOpusConformancePCM$' -count=1 -v
```

The PCM test decodes each stream at 48 kHz in mono and stereo, checks the final range of every packet and invokes `opus_compare` on the signed 16-bit little-endian PCM. Either `.dec` or `m.dec` may match, as in the official test runner. `OPUS_COMPARE` defaults to `opus_compare` on PATH. The tool is only required when running the external PCM test; a missing tool is an error when the test vectors are configured. No delay compensation is applied. Lower output rates are not tested here. Loss recovery is not exercised by these tests.

## Decoder output format

`Decoder` returns native PCM (SILK at 8/12/16 kHz, CELT and Hybrid at 48 kHz), with rate and channel count reported for each packet. `NewDecoder(rate, channels)` creates a `FixedDecoder` with a constant output format:

```go
decoder, err := opus.NewDecoder(48000, 1)
if err != nil {
    return err
}
pcm := make([]int16, 48000*120/1000)
n, err := decoder.Decode(pcm, packet)
```

Supported output rates are 8, 12, 16, 24 and 48 kHz, with one or two channels. `n` counts interleaved `int16` samples, and `Reset` retains the configuration. SILK is resampled to 48 kHz before mixing CELT transition audio. Below 48 kHz, an additional streaming low-pass filter adds 1 ms of delay. Channel conversion happens after native channel synthesis; it is not identical to the fixed-output-channel synthesis in libopus. The fixed format alone does not establish PCM conformance.

## Packet loss concealment

When the duration of a lost packet is known, `FixedDecoder.Conceal(pcm, duration)` returns the corresponding number of interleaved samples in the configured format. Durations must be multiples of 2.5 ms, from 2.5 to 120 ms. After a SILK or Hybrid packet, losses in multiples of 10 ms use native LPC/LTP excitation PLC, advancing the prediction, stereo mixing and resampling state. Hybrid additionally conceals the CELT high band with decaying spectral noise. SILK and Hybrid gaps are processed as 20 ms internal frames with an optional 10 ms tail. CELT-only losses use native LPC pitch extrapolation when a reliable period is detected in the 48 kHz synthesis history, or decaying spectral noise otherwise. Pitch concealment advances the postfilter and de-emphasis history and folds the predicted overlap for the next inverse MDCT. CELT gaps are split into the largest supported 20, 10, 5 or 2.5 ms frames that fit, switching to spectral noise for frames starting after 100 ms of loss. Pending CELT transitions, unsupported SILK/Hybrid durations and subsequent losses within a PCM fallback gap use PCM extrapolation instead. PCM concealment fades to silence over 60 or 20 ms and crossfades the next decoded packet over 2.5 ms. `Reset` clears the concealment history.

Native SILK PLC attenuates the excitation, adds comfort noise estimated from inactive SILK frames, and applies a recovery fade. Comfort noise uses separate LPC synthesis history, and long losses can retain the estimated noise floor. The implementation is not bit-exact with libopus. CELT spectral noise (including the Hybrid high band) decays toward the estimated background energy, not necessarily silence. CELT pitch PLC uses a simplified periodicity check, LPC analysis and energy limiting; it is not bit-exact with libopus. PCM fallback does not advance codec prediction or resampling state. Callers must explicitly report losses; `Decode` still rejects missing frames, and the native-rate `Decoder` is unchanged.

`FixedDecoder.DecodeFEC(pcm, nextPacket, duration)` can recover one lost mono or stereo SILK or Hybrid packet when the following packet contains usable LBRR, the loss is at least as long as the first compressed frame, and the mode, bandwidth and channel layout are unchanged. It advances the SILK prediction and resampling state. A zero count and nil error means no usable redundancy; fall back to `Conceal`. Always decode the following packet normally afterwards. For Hybrid, LBRR contains only the SILK layer. The CELT high band is concealed with decaying spectral noise, advancing the energy and synthesis history. Partial masks are supported in either channel. When mid redundancy is missing, the previous stereo predictor is reused. Missing internal SILK frames use native-rate excitation PLC with pitch prediction, randomized excitation, LPC bandwidth expansion and a recovery fade. This advances LPC/LTP history and adds estimated comfort noise where needed. For multi-frame Opus packets, only the first compressed frame of the following packet is used. If the lost duration exceeds that frame duration, the earlier part is concealed using native PLC before recovering the final frame with FEC. A loss duration must be a multiple of 10 ms and at most 120 ms. If the first frame has no LBRR, fall back to whole-packet PLC even when later frames contain LBRR.
