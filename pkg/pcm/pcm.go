package pcm

import (
	"math"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
)

func ceil(x float32) int {
	d, fract := math.Modf(float64(x))
	if fract == 0.0 {
		return int(d)
	}
	return int(d) + 1
}

func Downsample(k float32) func([]int16) []int16 {
	var sampleN, sampleSum float32

	return func(src []int16) (dst []int16) {
		var i int
		dst = make([]int16, ceil((float32(len(src))+sampleN)/k))
		for _, sample := range src {
			sampleSum += float32(sample)
			sampleN++
			if sampleN >= k {
				dst[i] = int16(sampleSum / k)
				i++

				sampleSum = 0
				sampleN -= k
			}
		}
		return dst[:i]
	}
}

func Upsample(k float32) func([]int16) []int16 {
	var sampleN float32

	return func(src []int16) (dst []int16) {
		var i int
		dst = make([]int16, ceil(k*float32(len(src))))
		for _, sample := range src {
			sampleN += k
			for sampleN > 0 {
				dst[i] = sample
				i++

				sampleN -= 1
			}
		}
		return dst[:i]
	}
}

func FlipEndian(src []byte) (dst []byte) {
	var i, j int
	n := len(src) &^ 1 // Ignore incomplete PCM sample.
	dst = make([]byte, n)
	for i < n {
		x := src[i]
		i++
		dst[j] = src[i]
		j++
		i++
		dst[j] = x
		j++
	}
	return
}

func Transcode(dst, src *core.Codec) func([]byte) []byte {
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
				dst[i] = PCMUtoPCM(sample)
				i++
			}
			return
		}
	case core.CodecPCMA:
		reader = func(src []byte) (dst []int16) {
			var i int
			dst = make([]int16, len(src))
			for _, sample := range src {
				dst[i] = PCMAtoPCM(sample)
				i++
			}
			return
		}
	}

	if src.Channels > 1 {
		filters = append(filters, Downsample(float32(src.Channels)))
	}

	srcRate, dstRate := src.SampleRate(), dst.SampleRate()
	if srcRate == 0 || dstRate == 0 {
		return nil
	}

	if srcRate != dstRate {
		filters = append(filters, resample(srcRate, dstRate))
	}

	if dst.Channels > 1 {
		filters = append(filters, Upsample(float32(dst.Channels)))
	}

	switch dst.Name {
	case core.CodecG722:
		var encoder g722.Encoder
		writer = func(src []int16) (dst []byte) {
			// Important, we might lose one sample here!
			// This is done to simplify implementation.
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
				dst[i] = PCMtoPCMU(sample)
				i++
			}
			return
		}
	case core.CodecPCMA:
		writer = func(src []int16) (dst []byte) {
			var i int
			dst = make([]byte, len(src))
			for _, sample := range src {
				dst[i] = PCMtoPCMA(sample)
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

func ConsumerCodecs() []*core.Codec {
	return []*core.Codec{
		{Name: core.CodecPCML},
		{Name: core.CodecPCM},
		{Name: core.CodecPCMA},
		{Name: core.CodecPCMU},
	}
}

func ProducerCodecs() []*core.Codec {
	return []*core.Codec{
		{Name: core.CodecPCML, ClockRate: 16000},
		{Name: core.CodecPCM, ClockRate: 16000},
		{Name: core.CodecPCML, ClockRate: 8000},
		{Name: core.CodecPCM, ClockRate: 8000},
		{Name: core.CodecPCMA, ClockRate: 8000},
		{Name: core.CodecPCMU, ClockRate: 8000},
		{Name: core.CodecPCML, ClockRate: 22050}, // wyoming-snd-external
	}
}
