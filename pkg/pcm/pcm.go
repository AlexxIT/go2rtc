package pcm

import (
	"math"

	"github.com/AlexxIT/go2rtc/pkg/core"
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
