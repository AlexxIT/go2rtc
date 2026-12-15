package transcode

import (
	"encoding/binary"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// newDecoder converts encoded audio to interleaved signed 16-bit samples.
func newDecoder(codec *core.Codec) func([]byte) []int16 {
	switch codec.Name {
	case core.CodecOpus:
		channels := int(max(codec.Channels, 1))
		decoder, err := opus.NewDecoder(48000, channels)
		if err != nil {
			return nil
		}

		// An Opus packet may contain up to 120 ms of audio.
		pcm := make([]int16, 5760*channels)
		return func(src []byte) []int16 {
			n, err := decoder.Decode(pcm, src)
			if err != nil {
				return nil
			}
			return pcm[:n]
		}

	case core.CodecAAC:
		decoder, err := aac.NewDecoder(aac.LCConfig(codec))
		if err != nil {
			return nil
		}

		// Reuse the PCM buffer; the downstream encoder consumes it synchronously.
		var samples []int16
		return func(src []byte) []int16 {
			var err error
			samples, err = decoder.Decode(samples[:0], src)
			if err != nil {
				return nil
			}
			return samples
		}

	case core.CodecG722:
		var decoder g722.Decoder

		return func(src []byte) []int16 {
			// Each G.722 byte represents two 16 kHz PCM samples.
			dst := make([]int16, len(src)*2)
			decoder.Decode(dst, src)
			return dst
		}

	case core.CodecPCML:
		return func(src []byte) []int16 {
			dst := make([]int16, len(src)/2)
			for i := range dst {
				dst[i] = int16(binary.LittleEndian.Uint16(src[2*i:]))
			}
			return dst
		}
	case core.CodecPCM:
		return func(src []byte) []int16 {
			dst := make([]int16, len(src)/2)
			for i := range dst {
				dst[i] = int16(binary.BigEndian.Uint16(src[2*i:]))
			}
			return dst
		}
	case core.CodecPCMU:
		return func(src []byte) []int16 {
			dst := make([]int16, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMUtoPCM(sample)
			}
			return dst
		}
	case core.CodecPCMA:
		return func(src []byte) []int16 {
			dst := make([]int16, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMAtoPCM(sample)
			}
			return dst
		}
	}
	return nil
}

func canDecode(codec *core.Codec) bool {
	if codec == nil {
		return false
	}

	switch codec.Name {
	case core.CodecAAC:
		return aac.LCConfig(codec) != nil
	default:
		return validCommonFormat(codec)
	}
}
