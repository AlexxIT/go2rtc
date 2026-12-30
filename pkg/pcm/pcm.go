package pcm

import "github.com/AlexxIT/go2rtc/pkg/core"

// StereoToMono averages the two channels of interleaved PCM.
func StereoToMono(src []int16) []int16 {
	dst := make([]int16, len(src)/2)
	for i := range dst {
		dst[i] = int16((int32(src[2*i]) + int32(src[2*i+1])) / 2)
	}
	return dst
}

// MonoToStereo duplicates each mono sample into both channels.
func MonoToStereo(src []int16) []int16 {
	dst := make([]int16, len(src)*2)
	for i, sample := range src {
		dst[2*i], dst[2*i+1] = sample, sample
	}
	return dst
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
