package transcode

import (
	"encoding/binary"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// newEncoder converts interleaved signed 16-bit PCM to encoded audio.
// It emits complete payloads and their durations in RTP clock ticks.
// The callback runs synchronously; partial frames may be buffered.
func newEncoder(codec *core.Codec, rate uint32, channels int, emit func([]byte, uint32)) func([]int16) {
	switch codec.Name {
	case core.CodecOpus:
		// Use a smaller fixed bit budget for narrowband and wideband audio.
		bitrate := 32000
		switch rate {
		case 8000:
			bitrate = 16000
		case 16000:
			bitrate = 24000
		}
		encoder, err := opus.NewCELTEncoder(int(rate), channels, bitrate*channels)
		if err != nil {
			return nil
		}

		// Opus uses a 48 kHz RTP clock and 20 ms frames (960 ticks).
		frameSize := encoder.FrameSamples()
		frame := make([]int16, 0, frameSize)
		return func(samples []int16) {
			for len(samples) > 0 {
				n := min(frameSize-len(frame), len(samples))
				frame = append(frame, samples[:n]...)
				samples = samples[n:]

				if len(frame) < frameSize {
					continue
				}

				payload := make([]byte, encoder.PacketSize())
				n, err := encoder.Encode(payload, frame)
				frame = frame[:0]
				if err == nil {
					emit(payload[:n], 960)
				}
			}
		}

	case core.CodecAAC:
		// Target two bits per sample per channel (e.g. 32 kbit/s at 16 kHz mono).
		bitrate := int(codec.ClockRate) * channels * 2
		encoder, err := aac.NewEncoder(codec.ClockRate, channels, bitrate)
		if err != nil {
			return nil
		}

		// AAC-LC needs 1024 samples per channel. Keep incomplete frames
		// between calls and emit every complete frame from larger inputs.
		frameSize := aac.AUTime * channels
		frame := make([]int16, 0, frameSize)

		return func(samples []int16) {
			for len(samples) > 0 {
				n := min(frameSize-len(frame), len(samples))
				frame = append(frame, samples[:n]...)
				samples = samples[n:]

				if len(frame) < frameSize {
					continue
				}

				payload, err := encoder.Encode(nil, frame)
				frame = frame[:0]
				if err == nil {
					emit(payload, aac.AUTime)
				}
			}
		}

	case core.CodecFLAC:
		encode := flac.NewEncoder(core.CodecPCM, codec.ClockRate, codec.Channels)
		if encode == nil {
			return nil
		}

		return func(src []int16) {
			emit(encode(encodePCM(src)), uint32(len(src)/channels))
		}

	case core.CodecG722:
		var encoder g722.Encoder
		var pending int16
		var odd bool

		return func(src []int16) {
			if len(src) == 0 {
				return
			}

			// G.722 consumes pairs of samples. Keep an unpaired sample
			// for the next call rather than dropping it after resampling.
			if odd {
				src = append([]int16{pending}, src...)
			}
			n := len(src) &^ 1
			odd = n != len(src)
			if odd {
				pending = src[n]
			}

			dst := make([]byte, n/2)
			encoder.Encode(dst, src[:n])
			emit(dst, uint32(len(dst)))
		}

	case core.CodecPCML:
		return func(src []int16) {
			dst := make([]byte, len(src)*2)
			for i, sample := range src {
				binary.LittleEndian.PutUint16(dst[2*i:], uint16(sample))
			}
			emit(dst, uint32(len(src)/channels))
		}
	case core.CodecPCM:
		return func(src []int16) {
			emit(encodePCM(src), uint32(len(src)/channels))
		}
	case core.CodecPCMU:
		return func(src []int16) {
			dst := make([]byte, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMtoPCMU(sample)
			}
			emit(dst, uint32(len(src)/channels))
		}
	case core.CodecPCMA:
		return func(src []int16) {
			dst := make([]byte, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMtoPCMA(sample)
			}
			emit(dst, uint32(len(src)/channels))
		}
	}
	return nil
}

// Choose the smallest supported CELT input rate that preserves the source
// bandwidth. G.722's actual PCM rate is supplied by Codec.SampleRate.
func opusEncoderRate(rate uint32) uint32 {
	switch {
	case rate <= 8000:
		return 8000
	case rate <= 16000:
		return 16000
	case rate <= 24000:
		return 24000
	default:
		return 48000
	}
}

func encodePCM(src []int16) []byte {
	dst := make([]byte, len(src)*2)
	for i, sample := range src {
		binary.BigEndian.PutUint16(dst[2*i:], uint16(sample))
	}
	return dst
}

func canEncode(codec *core.Codec) bool {
	if codec == nil {
		return false
	}

	switch codec.Name {
	case core.CodecAAC:
		// Some cameras omit FMTP for backchannel audio. Assume AAC-LC/AAC-hbr.
		if codec.IsRTP() && codec.FmtpLine == "" {
			return aac.SupportsRate(codec.ClockRate) && codec.Channels <= 2
		}

		// LCConfig also validates the AU headers for RTP output.
		return aac.LCConfig(codec) != nil
	case core.CodecFLAC:
		return !codec.IsRTP() && flac.SupportsRate(codec.ClockRate) && codec.Channels <= 2
	default:
		return validCommonFormat(codec)
	}
}
