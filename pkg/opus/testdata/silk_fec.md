# SILK FEC reference vectors

`silk_fec.json.gz` contains libopus 1.5.2 mono SILK packets generated from
`silk_speech.pcm.gz` (at 8, 12 and 16 kHz, taking input samples at the
corresponding positions in the original 16 kHz recording). Encoder settings:
VOIP application, voice signal, 24 kbit/s VBR, forced bandwidth matching
the input rate, in-band FEC enabled, packet loss percentage 30. The encoder
uses 10, 20, 40 or 60 ms frames.

Each entry contains the successfully received packets, followed by `next`
(the packet after one dropped packet). Reference PCM and final range are
from a libopus decoder at 48 kHz mono, first with `decode_fec=1` for the lost
packet duration and then with `decode_fec=0` for the same received packet.
`available=false` marks absent or unsupported LBRR, for which the local
implementation deliberately uses PLC. These fixtures need no external
library at test time. SNR against libopus is a decoder regression metric,
not a perceptual audio quality metric.

## Stereo FEC

`stereo_fec.json.gz` uses the same fixture format but with 48 kHz stereo
reference PCM. The encoder inputs combine the original speech and a copy
shifted by 1600 samples (70/20 and 20/70 percent for left/right). Settings:
VOIP application, voice signal, forced stereo and bandwidth, VBR, FEC
and 25 percent packet loss. SILK uses 32 or 48 kbit/s at 8, 12 or 16 kHz;
Hybrid uses 48 or 64 kbit/s at 48 kHz, with SWB or FB bandwidth and a
low-amplitude opposite-phase 9700 Hz tone added to the speech. SILK uses
10/20/40/60 ms frames; Hybrid uses 10/20 ms frames. The fixtures cover all
16 bandwidth/duration pairs with complete mid and side LBRR and include
one unavailable LBRR case. Two side-only cases were moved to
`side_fec.json.gz`.

## Partial FEC

`partial_fec.json.gz` uses the same encoder settings and reference format.
It contains 14 recoverable partial masks (including missing leading or
trailing mid frames, missing side frames and Hybrid); the previously
unsupported side-only mask was moved to `side_fec.json.gz`. Three
previously unsupported vectors were moved here from the complete FEC
suites. The PCM
regression threshold is lower because missing SILK frames use approximate
excitation PLC; the next frame is also compared against whole-packet PLC.

`trailing_fec.json.gz` contains 12 additional cases with a missing final
mid frame, selected from libopus 1.5.2 SILK encodes at 16/24/32 kbit/s
per channel, with 40/60 ms frames, forced NB/MB/WB, mono or stereo,
voice signal, VOIP, VBR, FEC and 30 percent packet loss. The input is
the same speech fixture, with the stereo mixing described above.
The tests compare both recovered and subsequent PCM against libopus
and against native whole-packet PLC.

`side_fec.json.gz` contains eleven stereo cases with side redundancy but
missing corresponding mid redundancy. Eight use the trailing-FEC encoder
settings above; three were previously unavailable cases in the stereo
and partial suites (10 ms NB SILK and Hybrid, and 60 ms WB SILK). The
lost mid frames use native SILK PLC and the previous stereo predictor.
Reference PCM and entropy ranges are from
libopus 1.5.2. Tests also compare both frames against whole-packet PLC.

## Multi-frame FEC

`multi_fec.json.gz` contains libopus 1.5.2 SILK and Hybrid encodes
using the speech inputs above, VOIP, forced bandwidth and channels,
24 kbit/s per channel for SILK and 32 kbit/s per channel for Hybrid,
VBR, FEC and 30 percent packet loss. The libopus repacketizer combines
2, 3 or 6 consecutive compressed frames into each packet (up to 120 ms).
The reference uses `decode_fec=1` for the entire lost packet duration,
then normal decoding. Ten cases have first-frame LBRR; one has LBRR
only in a later frame and must return unavailable. The PLC prefix is
approximate, so the SNR threshold includes difficult recovery cases.

## SILK PLC

`silk_plc.json.gz` uses the same encoder inputs and settings as the mono
and stereo SILK FEC vectors. It contains four received packets, a lost
packet (10/20/40/60 ms), and the next received packet for every SILK
rate/channel/duration combination. The `fec` field holds the PCM produced
by libopus 1.5.2 at 48 kHz with `opus_decode` called with a null packet,
zero length and `decode_fec=0`, rather than decoding LBRR. The `after`
field holds the next normally decoded packet. These vectors test native
SILK concealment and recovery without an external library.

## Hybrid PLC

`hybrid_plc.json.gz` uses the Hybrid mono and stereo FEC encoder inputs
and the same null-packet decoder calls as `silk_plc.json.gz`. The first
eight fixtures cover SWB/FB, 10/20 ms and mono/stereo combinations. The
last four include difficult concealment and recovery cases, including
one where the next frame is less accurate than with PCM extrapolation.
Reference PCM and final ranges are from libopus 1.5.2 at 48 kHz.

## CELT PLC

`celt_plc.json.gz` uses libopus 1.5.2 restricted-low-delay encoding at
48 kHz, forced NB/WB/SWB/FB bandwidth and mono/stereo, CBR at
24/32/48/64 kbit/s per channel respectively. The inputs are deterministic
uniform noise (Python Random seed 42, samples from -10000 to 10000),
the speech fixture upsampled by sample repetition, and a 200/250 Hz tone
with a 1200 Hz harmonic. Each fixture includes seven received packets,
a loss of one or more packets and the next received packet. `fec` holds
null-packet PLC output at 48 kHz and `after` the next decoded PCM. The
first eight fixtures cover all bandwidths, channels and frame lengths
(2.5/5/10/20 ms); the next two cover weaker noise PLC/recovery cases.
The last two tone fixtures exercise native pitch PLC. Additional
`celt_pitch_plc.json.gz` fixtures use the same generator and reference
calls, covering 5/10 ms speech and tone frames, longer speech history,
60 ms pitch concealment and a 120 ms pitch-to-noise transition,
including the least accurate long-loss cases. Noise and pitch PLC
are approximate: the SNR bounds are regression checks,
not conformance thresholds.

## SILK comfort noise

`silk_cng.json.gz` contains libopus 1.5.2 SILK packets encoded from
deterministic uniform noise (Python Random seed 70, amplitudes 30, 100
or 300 PCM units), using VOIP, voice signal, forced bandwidth and
channels, 24 kbit/s per channel VBR, and DTX disabled. The six cases
cover NB/MB/WB, mono/stereo and 10/20/40/60 ms packet durations. Each
contains 30 received packets, five consecutive 120 ms PLC calls and
the next received packet. `fec` contains the last 120 ms of concealment
at 48 kHz. The CNG test compares RMS, not individual noise samples;
`after` and `nextRng` describe the subsequent normally decoded packet.
