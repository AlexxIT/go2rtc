package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

func Bytes(dst, src *core.Codec) func([]byte) []byte {
	if src.Name == core.CodecG722 && dst.Name == core.CodecG722 {
		return func(b []byte) []byte { return b }
	}

	var reader func([]byte) []int16
	var writer func([]int16) []byte
	var filters []func([]int16) []int16

	switch src.Name {
	case core.CodecG722:
		var decoder g722.Decoder
		reader = func(src []byte) (dst []int16) {
			dst = make([]int16, len(src)*2)
			decoder.Decode(dst, src)
			return
		}
	case core.CodecPCML:
		reader = func(src []byte) (dst []int16) {
			var i, j int
			n := len(src) &^ 1 // Ignore incomplete PCM sample.
			dst = make([]int16, n/2)
			for i < n {
				lo := src[i]
				i++
				hi := src[i]
				i++
				dst[j] = int16(hi)<<8 | int16(lo)
				j++
			}
			return
		}
	case core.CodecPCM:
		reader = func(src []byte) (dst []int16) {
			var i, j int
			n := len(src) &^ 1 // Ignore incomplete PCM sample.
			dst = make([]int16, n/2)
			for i < n {
				hi := src[i]
				i++
				lo := src[i]
				i++
				dst[j] = int16(hi)<<8 | int16(lo)
				j++
			}
			return
		}
	case core.CodecPCMU:
		reader = func(src []byte) (dst []int16) {
			var i int
			dst = make([]int16, len(src))
			for _, sample := range src {
				dst[i] = pcm.PCMUtoPCM(sample)
				i++
			}
			return
		}
	case core.CodecPCMA:
		reader = func(src []byte) (dst []int16) {
			var i int
			dst = make([]int16, len(src))
			for _, sample := range src {
				dst[i] = pcm.PCMAtoPCM(sample)
				i++
			}
			return
		}
	}

	if src.Channels > 1 {
		filters = append(filters, pcm.Downsample(float32(src.Channels)))
	}

	srcRate, dstRate := src.SampleRate(), dst.SampleRate()
	if srcRate == 0 || dstRate == 0 {
		return nil
	}

	if srcRate != dstRate {
		filters = append(filters, pcm.Resample(srcRate, dstRate))
	}

	if dst.Channels > 1 {
		filters = append(filters, pcm.Upsample(float32(dst.Channels)))
	}

	switch dst.Name {
	case core.CodecG722:
		var encoder g722.Encoder
		writer = func(src []int16) (dst []byte) {
			// Drop an unpaired sample at the packet boundary.
			n := len(src) / 2
			dst = make([]byte, n)
			encoder.Encode(dst, src[:n*2])
			return
		}
	case core.CodecPCML:
		writer = func(src []int16) (dst []byte) {
			var i int
			dst = make([]byte, len(src)*2)
			for _, sample := range src {
				dst[i] = byte(sample)
				i++
				dst[i] = byte(sample >> 8)
				i++
			}
			return
		}
	case core.CodecPCM:
		writer = func(src []int16) (dst []byte) {
			var i int
			dst = make([]byte, len(src)*2)
			for _, sample := range src {
				dst[i] = byte(sample >> 8)
				i++
				dst[i] = byte(sample)
				i++
			}
			return
		}
	case core.CodecPCMU:
		writer = func(src []int16) (dst []byte) {
			var i int
			dst = make([]byte, len(src))
			for _, sample := range src {
				dst[i] = pcm.PCMtoPCMU(sample)
				i++
			}
			return
		}
	case core.CodecPCMA:
		writer = func(src []int16) (dst []byte) {
			var i int
			dst = make([]byte, len(src))
			for _, sample := range src {
				dst[i] = pcm.PCMtoPCMA(sample)
				i++
			}
			return
		}
	}

	if reader == nil || writer == nil {
		return nil
	}

	return func(b []byte) []byte {
		samples := reader(b)
		for _, filter := range filters {
			samples = filter(samples)
		}
		return writer(samples)
	}
}
