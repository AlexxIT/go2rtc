# SILK speech fixture

`silk_speech.pcm.gz` contains 192 frames of synthetic speech (3.84 s),
mono signed 16-bit little-endian PCM at 16000 Hz. It was generated from
an original test sentence, not a third-party speech recording:

```sh
espeak -v en-us -s 150 -w speech.wav 'Someone is at the front door. Please wait a moment.'
ffmpeg -i speech.wav -ar 16000 -ac 1 -f s16le speech.pcm
head -c 122880 speech.pcm | gzip -n -9 > silk_speech.pcm.gz
```

The Go tests need neither eSpeak nor FFmpeg. They measure aligned PCM SNR
and verify the packet size and cumulative bitrate. The SNR thresholds are
regression floors for the current encoder, not a quality target.

To measure a real recording without adding it to the repository:

```sh
ffmpeg -i recording.wav -ar 16000 -ac 1 -f s16le /tmp/recording.pcm
OPUS_TEST_PCM=/tmp/recording.pcm go test ./pkg/opus -run TestSILKSpeechQuality/external -v -count=1
```

SNR is a waveform error measure, not a perceptual speech quality score.
