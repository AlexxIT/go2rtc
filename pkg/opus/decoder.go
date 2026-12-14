package opus

import (
	"errors"
	"io"
	"time"
)

// Decoder decodes Opus packets to interleaved signed 16-bit PCM.
// The zero value is ready to use. Use one decoder per audio stream.
// Currently only SILK is supported; PLC, FEC recovery and mode transitions
// are not implemented. Decoder is not safe for concurrent use.
type Decoder struct {
	silk silkDecoder
}

// Reset discards the prediction history (for example, on stream restart).
func (d *Decoder) Reset() {
	*d = Decoder{}
}

// Decode decodes one complete Opus packet (including its TOC). It returns
// the number of int16 samples written, native sample rate and channel count.
// Both the rate and channel count can change between packets. Resampling
// and channel conversion are the responsibility of the caller.
// dst must have room for the entire packet (at most 120 ms of audio).
// On error n, rate and channels are zero; dst and decoder history are unchanged.
// Entropy-coded payload corruption is not always detectable.
func (d *Decoder) Decode(dst []int16, packet []byte) (n, rate, channels int, err error) {
	frames, err := splitFrames(packet)
	if err != nil {
		return 0, 0, 0, err
	}

	config := packet[0] >> 3
	if parseMode(config) != "silk" {
		return 0, 0, 0, errors.New("opus: unsupported mode")
	}

	rate = int(parseSampleRate(config))
	channels = int(parseChannels(packet[0] >> 2 & 1))
	ms := int(parseFrameSize(config) / time.Millisecond)
	samples := rate * ms / 1000 * channels
	n = samples * len(frames)
	if len(dst) < n {
		return 0, 0, 0, io.ErrShortBuffer
	}

	// Zero- and one-byte payloads require PLC/DTX, not normal decoding.
	for _, frame := range frames {
		if len(frame) <= 1 {
			return 0, 0, 0, errors.New("opus: missing frame (PLC not supported)")
		}
	}

	// All checks precede decoding. SILK can omit trailing zero bytes, so
	// the range decoder may legitimately consume more bits than are stored.
	subframes, count := min(ms, 20)/5, max(1, ms/20)
	for i, frame := range frames {
		r := newRangeDecoder(frame)
		d.silk.decode(&r, dst[i*samples:(i+1)*samples], rate, subframes, count, channels)
	}
	return n, rate, channels, nil
}
