package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// newFilter converts the sample rate and channel count of interleaved PCM.
func newFilter(dst, src *core.Codec) func([]int16) []int16 {
	srcRate, dstRate := src.SampleRate(), dst.SampleRate()

	srcChannels, dstChannels := int(max(src.Channels, 1)), int(max(dst.Channels, 1))

	// Downmix before resampling and duplicate channels afterwards so that
	// only the necessary channels are resampled. Stereo stays stereo.
	var filters []func([]int16) []int16

	if srcChannels > dstChannels {
		filters = append(filters, pcm.StereoToMono)
	}

	if srcRate != dstRate {
		filters = append(filters, pcm.Resample(srcRate, dstRate, min(srcChannels, dstChannels)))
	}

	if srcChannels < dstChannels {
		filters = append(filters, pcm.MonoToStereo)
	}

	return func(samples []int16) []int16 {
		for _, filter := range filters {
			samples = filter(samples)
		}
		return samples
	}
}
