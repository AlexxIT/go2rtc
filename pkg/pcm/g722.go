package pcm

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/pion/rtp"
)

// CanTranscode reports whether Transcode supports the given concrete formats.
func CanTranscode(dst, src *core.Codec) bool {
	valid := func(c *core.Codec) bool {
		if c.ClockRate < 8000 || c.ClockRate > 192000 {
			return false
		}
		switch c.Name {
		case core.CodecPCM, core.CodecPCML, core.CodecPCMA, core.CodecPCMU:
			return c.Channels <= 2
		case core.CodecG722:
			return c.ClockRate == g722.ClockRate && c.Channels <= 1
		}
		return false
	}
	return valid(dst) && valid(src)
}

// TargetCodec resolves a matching alias to the first real codec with the same
// payload type. Aliases are always appended after the negotiated codecs.
func TargetCodec(media *core.Media, alias *core.Codec) *core.Codec {
	for _, codec := range media.Codecs {
		if codec.PayloadType == alias.PayloadType && codec.ClockRate != 0 {
			return codec
		}
	}
	return nil
}

// SplitG722 limits transcoded G.722 RTP packets without waiting for another
// input packet. TranscodeHandler provides an end-of-payload timestamp.
func SplitG722(handler core.HandlerFunc) core.HandlerFunc {
	const maxPayload = 1000
	var seq uint16
	return func(packet *rtp.Packet) {
		payload := packet.Payload
		ts := packet.Timestamp - uint32(len(payload))
		for len(payload) > 0 {
			n := min(len(payload), maxPayload)
			clone := *packet
			clone.Payload = payload[:n]
			clone.Timestamp = ts
			ts += uint32(n)
			clone.SequenceNumber = seq
			seq++
			handler(&clone)
			payload = payload[n:]
		}
	}
}

// G722ToFLAC decodes G.722 to 16 kHz PCM for the verbatim FLAC encoder.
func G722ToFLAC(handler core.HandlerFunc) core.HandlerFunc {
	src := &core.Codec{Name: core.CodecG722, ClockRate: g722.ClockRate}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: g722.SampleRate}
	return TranscodeHandler(dst, src, FLACEncoder(dst.Name, dst.ClockRate, handler))
}
