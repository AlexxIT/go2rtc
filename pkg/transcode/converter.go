package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

// Bytes converts codec payloads to a single PCM, G.711 or G.722 payload.
// AAC and Opus input must contain one complete access unit or Opus packet.
// Use Handler for RTP packetized AAC or AAC/FLAC/Opus output.
func Bytes(dst, src *core.Codec) func([]byte) []byte {
	if !CanTranscode(dst, src) || pcm.BytesPerRTPTick(dst) == 0 {
		return nil
	}

	// These output codecs produce at most one payload per input call.
	var payload []byte
	convert := newConverter(dst, src, func(out []byte, _ uint32) { payload = out })
	if convert == nil {
		return nil
	}

	return func(b []byte) []byte {
		convert(b)
		out := payload
		payload = nil
		return out
	}
}

// newConverter converts complete codec payloads without RTP loss detection.
func newConverter(dst, src *core.Codec, emit func([]byte, uint32)) func([]byte) {
	convert := newPacketConverter(dst, src, emit)
	if convert == nil {
		return nil
	}

	return func(b []byte) { convert(b, nil) }
}

// newPacketConverter connects the decoder, PCM filter and encoder.
// A nil RTP header means raw input. The encoder may emit zero or more
// payloads with RTP clock durations.
func newPacketConverter(dst, src *core.Codec, emit func([]byte, uint32)) func([]byte, *rtp.Header) {
	// G.722 has a single supported format. Avoid decoding and reencoding it.
	if src.Name == core.CodecG722 && dst.Name == core.CodecG722 {
		return func(b []byte, _ *rtp.Header) { emit(b, uint32(len(b))) }
	}

	rate, channels := dst.SampleRate(), int(max(dst.Channels, 1))
	var encode func([]int16)
	if dst.Name == core.CodecOpus {
		var bitrate int
		rate, channels, bitrate = opusEncoderFormat(dst, src)
		encode = newOpusEncoder(rate, channels, bitrate, emit)
	} else {
		encode = newEncoder(dst, emit)
	}

	if encode == nil {
		return nil
	}
	filter := newFilter(rate, channels, src)

	output := func(samples []int16) {
		if len(samples) != 0 {
			encode(filter(samples))
		}
	}

	if src.Name == core.CodecOpus {
		return newOpusDecoder(src, output)
	}

	decode := newDecoder(src)
	if decode == nil {
		return nil
	}

	frameSize := pcm.BytesPerRTPTick(src)
	return func(b []byte, _ *rtp.Header) {
		// Ignore an incomplete input frame, including a partial stereo pair.
		if frameSize > 1 {
			b = b[:len(b)/frameSize*frameSize]
		}

		output(decode(b))
	}
}
