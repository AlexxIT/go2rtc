package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

// Handler converts packets to the concrete destination format.
func Handler(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	if !CanTranscode(dst, src) {
		return nil
	}

	// PCM and G.711 can be encoded directly to FLAC without an intermediate
	// sample buffer. This also preserves the original packet metadata.
	if dst.Name == core.CodecFLAC && pcm.BytesPerSample(src) != 0 {
		return flac.Encoder(src.Name, dst.ClockRate, dst.Channels, handler)
	}

	if dst.IsRTP() {
		// Use the negotiated payload type for every RTP output, after packetization.
		write := handler
		handler = func(packet *rtp.Packet) {
			packet.PayloadType = dst.PayloadType
			write(packet)
		}
		if dst.Name == core.CodecAAC {
			handler = aac.RTPPay(dst, handler)
		}
	}

	var seq uint16
	var ts uint32

	// An input packet may produce no output or several encoded frames.
	// Encoders emit synchronously, so the current packet is available here.
	var input *rtp.Packet
	convert := newPacketConverter(dst, src, func(payload []byte, duration uint32) {
		if len(payload) == 0 {
			return
		}

		// Number only emitted packets. Never modify the source packet.
		clone := *input
		clone.Payload = payload
		clone.Version = 2
		clone.SequenceNumber = seq
		clone.Timestamp = ts
		seq++

		ts += duration

		if dst.Name == core.CodecAAC {
			clone.Version = aac.RTPPacketVersionAAC
			clone.Marker = true
		}

		handler(&clone)
	})
	if convert == nil {
		return nil
	}

	h := func(packet *rtp.Packet) {
		input = packet
		convert(packet.Payload, &packet.Header)
		input = nil
	}

	// The AAC decoder consumes raw access units, not RTP AU headers.
	if src.Name == core.CodecAAC && src.IsRTP() {
		return aac.RTPDepay(src, h)
	}
	return h
}
