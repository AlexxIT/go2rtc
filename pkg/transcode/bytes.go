package transcode

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

// Bytes converts codec payloads to a single PCM, G.711 or G.722 payload.
// For AAC input, each call takes one raw access unit. Use Handler for RTP
// packetized AAC or AAC/FLAC output.
func Bytes(dst, src *core.Codec) func([]byte) []byte {
	if !CanTranscode(dst, src) || pcm.BytesPerRTPTick(dst) == 0 {
		return nil
	}

	// These output codecs produce at most one payload per input call.
	var payload []byte
	convert := newConverter(dst, src, func(out []byte) { payload = out })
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

// newConverter connects the decoder, PCM filter and encoder.
// The encoder may emit zero or more payloads synchronously for each input.
func newConverter(dst, src *core.Codec, emit func([]byte)) func([]byte) {
	// G.722 has a single supported format. Avoid decoding and reencoding it.
	if src.Name == core.CodecG722 && dst.Name == core.CodecG722 {
		return emit
	}

	decode := newDecoder(src)
	if decode == nil {
		return nil
	}

	filter := newFilter(dst, src)
	encode := newEncoder(dst, emit)
	if encode == nil {
		return nil
	}

	frameSize := pcm.BytesPerRTPTick(src)
	return func(b []byte) {
		// Ignore an incomplete input frame, including a partial stereo pair.
		if frameSize > 1 {
			b = b[:len(b)/frameSize*frameSize]
		}

		samples := decode(b)
		samples = filter(samples)
		encode(samples)
	}
}
