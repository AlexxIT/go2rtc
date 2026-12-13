package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

func Handler(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	var ts uint32
	frameSize := pcm.BytesPerRTPTick(dst)
	f := Bytes(dst, src)

	if frameSize == 0 || f == nil {
		return nil
	}

	return func(packet *rtp.Packet) {
		payload := f(packet.Payload)
		if len(payload) == 0 {
			return
		}

		clone := *packet
		clone.Payload = payload
		clone.Timestamp = ts

		// Advance by the actual number of output audio frames.
		ts += uint32(len(payload) / frameSize)

		handler(&clone)
	}
}
