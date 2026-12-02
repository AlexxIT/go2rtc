package pcm

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
)

// G722ToFLAC decodes G.722 to 16 kHz PCM for the verbatim FLAC encoder.
func G722ToFLAC(handler core.HandlerFunc) core.HandlerFunc {
	src := &core.Codec{Name: core.CodecG722, ClockRate: g722.ClockRate}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: g722.SampleRate}
	return TranscodeHandler(dst, src, FLACEncoder(dst.Name, dst.ClockRate, handler))
}
