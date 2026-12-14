package opus

import "errors"

const (
	// EncoderSampleRate is the PCM sample rate in Hz (mono).
	EncoderSampleRate = 16000
	// EncoderFrameSamples is the number of samples in a 20 ms frame.
	EncoderFrameSamples = EncoderSampleRate / 50
	// EncoderMaxPacketSize is the maximum encoded packet size, including TOC.
	EncoderMaxPacketSize = silkPacketMax
)

// Encoder encodes mono signed 16-bit PCM as SILK wideband Opus packets.
// The target bitrate is 24 kbit/s with constrained VBR.
// The zero value is ready to use. Use one encoder per audio stream.
// Encoder is not safe for concurrent use.
type Encoder struct {
	silk silkEncoder
}

// Reset discards the prediction history and bitrate credit.
func (e *Encoder) Reset() {
	*e = Encoder{}
}

// Encode encodes exactly EncoderFrameSamples PCM samples at EncoderSampleRate.
// It returns the number of bytes written, including the Opus TOC byte.
// A dst buffer of EncoderMaxPacketSize bytes is sufficient for any frame.
// On error, dst and encoder history are unchanged and n is zero.
func (e *Encoder) Encode(dst []byte, src []int16) (n int, err error) {
	if len(src) != EncoderFrameSamples {
		return 0, errors.New("opus: expected 320 PCM samples")
	}
	return e.silk.encode(dst, (*[EncoderFrameSamples]int16)(src))
}
