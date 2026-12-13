package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// Bytes converts codec payloads. For AAC, each call takes one raw access unit.
// Use Handler to convert RTP packetized AAC.
func Bytes(dst, src *core.Codec) func([]byte) []byte {
	if !CanTranscode(dst, src) {
		return nil
	}

	if src.Name == core.CodecG722 && dst.Name == core.CodecG722 {
		return func(b []byte) []byte { return b }
	}

	srcRate, dstRate := src.SampleRate(), dst.SampleRate()

	decode, encode := newDecoder(src), newEncoder(dst)
	if decode == nil || encode == nil {
		return nil
	}

	// Downmix before resampling and duplicate channels afterwards.
	// Keep both channels when converting stereo to stereo.
	var filters []func([]int16) []int16
	srcChannels, dstChannels := int(max(src.Channels, 1)), int(max(dst.Channels, 1))

	if srcChannels > dstChannels {
		filters = append(filters, pcm.StereoToMono)
	}
	if srcRate != dstRate {
		filters = append(filters, pcm.Resample(srcRate, dstRate, min(srcChannels, dstChannels)))
	}
	if srcChannels < dstChannels {
		filters = append(filters, pcm.MonoToStereo)
	}

	frameSize := pcm.BytesPerRTPTick(src)

	return func(b []byte) []byte {
		// Ignore an incomplete input frame, including a partial stereo pair.
		if frameSize > 1 {
			b = b[:len(b)/frameSize*frameSize]
		}
		samples := decode(b)
		for _, filter := range filters {
			samples = filter(samples)
		}
		return encode(samples)
	}
}
