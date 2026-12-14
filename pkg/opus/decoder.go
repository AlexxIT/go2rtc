package opus

import (
	"errors"
	"io"
	"time"
)

// Decoder decodes Opus packets to interleaved signed 16-bit PCM.
// The zero value is ready to use. Use one decoder per audio stream.
// Supports SILK, CELT and Hybrid, including mode transitions.
// PLC and FEC recovery are not implemented.
// Reset is required when changing CELT/Hybrid channel count.
// Decoder is not safe for concurrent use.
type Decoder struct {
	silk           silkDecoder
	celt           celtDecoder
	resampler      [2]silkResampler48
	mode           string
	prevRedundancy bool
	finalRange     uint32
}

// Reset discards the prediction history (for example, on stream restart).
func (d *Decoder) Reset() {
	*d = Decoder{}
}

// Decode decodes one complete Opus packet (including its TOC). It returns
// the number of int16 samples written, native sample rate and channel count.
// SILK uses its native sample rate; CELT and Hybrid return 48000 Hz PCM.
// The rate and channel count can change between SILK packets. Resampling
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
	mode := parseMode(config)

	rate = int(parseSampleRate(config))
	channels = int(parseChannels(packet[0] >> 2 & 1))
	ms := int(parseFrameSize(config) / time.Millisecond)
	samples := rate * ms / 1000 * channels
	f, isCELT := celtFrameFromTOC(packet[0])
	if isCELT {
		rate, samples = 48000, f.samples()*channels
		if (d.mode != "silk" || d.prevRedundancy) && d.celt.channels != 0 && d.celt.channels != channels {
			return 0, 0, 0, errors.New("opus: CELT channel count changed (reset required)")
		}
	}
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

	if isCELT {
		err = d.decodeCELTPacket(dst[:n], frames, f, mode)
		if err != nil {
			return 0, 0, 0, err
		}
		return n, rate, channels, nil
	}

	if err = d.decodeSILKPacket(dst[:n], frames, rate, ms, channels); err != nil {
		return 0, 0, 0, err
	}
	return n, rate, channels, nil
}
