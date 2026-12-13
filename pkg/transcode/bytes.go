package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

func Bytes(dst, src *core.Codec) func([]byte) []byte {
	if src.Name == core.CodecG722 && dst.Name == core.CodecG722 {
		return func(b []byte) []byte { return b }
	}

	srcRate, dstRate := src.SampleRate(), dst.SampleRate()
	if srcRate == 0 || dstRate == 0 {
		return nil
	}

	decode, encode := newDecoder(src), newEncoder(dst)
	if decode == nil || encode == nil {
		return nil
	}

	// The resampler operates on mono. Keep the original channels when
	// neither the channel count nor the sample rate changes.
	var filters []func([]int16) []int16
	convertChannels := src.Channels != dst.Channels || srcRate != dstRate
	if src.Channels > 1 && convertChannels {
		filters = append(filters, pcm.Downsample(float32(src.Channels)))
	}
	if srcRate != dstRate {
		filters = append(filters, pcm.Resample(srcRate, dstRate))
	}
	if dst.Channels > 1 && convertChannels {
		filters = append(filters, pcm.Upsample(float32(dst.Channels)))
	}

	return func(b []byte) []byte {
		samples := decode(b)
		for _, filter := range filters {
			samples = filter(samples)
		}
		return encode(samples)
	}
}
