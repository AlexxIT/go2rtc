package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

// Handler converts packets to the concrete destination format.
func Handler(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	if dst != nil && dst.Name == core.CodecFLAC {
		return flacHandler(dst, src, handler)
	}

	f := Bytes(dst, src)
	if f == nil {
		return nil
	}

	frameSize := pcm.BytesPerRTPTick(dst)
	var seq uint16
	var ts uint32

	convert := func(packet *rtp.Packet) {
		payload := f(packet.Payload)
		if len(payload) == 0 {
			return
		}

		clone := *packet
		clone.Version = 2
		clone.Payload = payload
		clone.SequenceNumber = seq
		clone.Timestamp = ts

		// Number only emitted packets; resampling may produce no output.
		seq++
		// Advance by the actual number of output audio frames.
		ts += uint32(len(payload) / frameSize)

		handler(&clone)
	}

	if src.Name == core.CodecAAC && src.IsRTP() {
		return aac.RTPDepay(convert)
	}
	return convert
}
