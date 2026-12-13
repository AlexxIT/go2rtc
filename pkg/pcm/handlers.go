package pcm

import (
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// RepackG711 - Repack G.711 PCMA/PCMU into frames of size 1024
//  1. Fixes WebRTC audio quality issue (monotonic timestamp)
//  2. Fixes Reolink Doorbell backchannel issue (zero timestamp)
//     https://github.com/AlexxIT/go2rtc/issues/331
func RepackG711(zeroTS bool, handler core.HandlerFunc) core.HandlerFunc {
	const PacketSize = 1024

	var buf []byte
	var seq uint16
	var ts uint32

	// fix https://github.com/AlexxIT/go2rtc/issues/432
	var mu sync.Mutex

	return func(packet *rtp.Packet) {
		mu.Lock()
		defer mu.Unlock()

		buf = append(buf, packet.Payload...)
		for len(buf) >= PacketSize {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					Marker:         true,
					PayloadType:    packet.PayloadType,
					SequenceNumber: seq,
					SSRC:           packet.SSRC,
				},
				Payload: buf[:PacketSize:PacketSize],
			}
			seq++
			if !zeroTS {
				pkt.Timestamp = ts
				ts += PacketSize
			}
			buf = buf[PacketSize:]
			// Keep output packets ordered across concurrent calls.
			handler(pkt)
		}
	}
}

// LittleToBig - convert PCM little endian to PCM big endian
func LittleToBig(handler core.HandlerFunc) core.HandlerFunc {
	return func(packet *rtp.Packet) {
		clone := *packet
		clone.Payload = FlipEndian(packet.Payload)
		handler(&clone)
	}
}

func TranscodeHandler(dst, src *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	var ts uint32
	frameSize := BytesPerRTPTick(dst)
	f := Transcode(dst, src)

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

func BytesPerSample(codec *core.Codec) int {
	switch codec.Name {
	case core.CodecPCML, core.CodecPCM:
		return 2
	case core.CodecPCMU, core.CodecPCMA:
		return 1
	}
	return 0
}

func BytesPerFrame(codec *core.Codec) int {
	if codec.Channels <= 1 {
		return BytesPerSample(codec)
	}
	return int(codec.Channels) * BytesPerSample(codec)
}

// BytesPerRTPTick returns the encoded byte count per RTP clock tick.
// G.722 encodes two PCM samples in one byte at an 8 kHz RTP clock.
func BytesPerRTPTick(codec *core.Codec) int {
	if codec.Name == core.CodecG722 {
		return 1
	}
	return BytesPerFrame(codec)
}

func FramesPerDuration(codec *core.Codec, duration time.Duration) int {
	return int(time.Duration(codec.ClockRate) * duration / time.Second)
}

func BytesPerDuration(codec *core.Codec, duration time.Duration) int {
	return BytesPerRTPTick(codec) * FramesPerDuration(codec, duration)
}
