package transcode

import (
	"encoding/binary"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// newEncoder converts interleaved signed 16-bit samples to encoded audio.
func newEncoder(codec *core.Codec) func([]int16) []byte {
	switch codec.Name {
	case core.CodecG722:
		var encoder g722.Encoder
		var pending int16
		var odd bool

		return func(src []int16) []byte {
			if len(src) == 0 {
				return nil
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
			return dst
		}
	case core.CodecPCML:
		return func(src []int16) []byte {
			dst := make([]byte, len(src)*2)
			for i, sample := range src {
				binary.LittleEndian.PutUint16(dst[2*i:], uint16(sample))
			}
			return dst
		}
	case core.CodecPCM:
		return func(src []int16) []byte {
			dst := make([]byte, len(src)*2)
			for i, sample := range src {
				binary.BigEndian.PutUint16(dst[2*i:], uint16(sample))
			}
			return dst
		}
	case core.CodecPCMU:
		return func(src []int16) []byte {
			dst := make([]byte, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMtoPCMU(sample)
			}
			return dst
		}
	case core.CodecPCMA:
		return func(src []int16) []byte {
			dst := make([]byte, len(src))
			for i, sample := range src {
				dst[i] = pcm.PCMtoPCMA(sample)
			}
			return dst
		}
	}
	return nil
}
