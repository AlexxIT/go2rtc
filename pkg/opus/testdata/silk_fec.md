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
`available=false` marks absent or incomplete LBRR, for which the local
implementation deliberately uses PLC. These fixtures need no external
library at test time. SNR against libopus is a decoder regression metric,
not a perceptual audio quality metric.
