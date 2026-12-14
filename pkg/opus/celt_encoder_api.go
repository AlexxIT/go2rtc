package opus

import (
	"errors"
	"io"
)

// CELTEncoder encodes interleaved signed 16-bit PCM into 20 ms CELT-only
// Opus packets at a fixed bitrate. Create it with NewCELTEncoder and use
// one encoder per audio stream. CELTEncoder is not safe for concurrent use.
type CELTEncoder struct {
	state        celtFrameEncoder
	transient    celtTransientDetector
	toc          byte
	frameSamples int
	packetSize   int
}

// NewCELTEncoder accepts input sample rates of 8000, 16000, 24000 or 48000 Hz,
// and one or two channels. Bitrate is the total number of bits per second,
// including TOC but excluding transport overhead, from 6000 to 510000.
// The bitrate is rounded to the nearest 400 bit/s (one byte per 20 ms).
func NewCELTEncoder(sampleRate, channels, bitrate int) (*CELTEncoder, error) {
	var toc byte
	switch sampleRate {
	case 8000:
		toc = 0x98 // NB
	case 16000:
		toc = 0xb8 // WB
	case 24000:
		toc = 0xd8 // SWB
	case 48000:
		toc = 0xf8 // FB
	default:
		return nil, errors.New("opus: unsupported CELT encoder sample rate")
	}
	if channels != 1 && channels != 2 {
		return nil, errors.New("opus: expected one or two channels")
	}
	if bitrate < 6000 || bitrate > 510000 {
		return nil, errors.New("opus: CELT encoder bitrate out of range")
	}

	return &CELTEncoder{
		state:        celtFrameEncoder{analysis: celtAnalysisState{upsample: 48000 / sampleRate, pitch: celtPrefilterState{enabled: true}}},
		toc:          toc | byte(channels-1)<<2,
		frameSamples: sampleRate / 50 * channels,
		packetSize:   (bitrate + 200) / 400,
	}, nil
}

// FrameSamples returns the number of int16 samples per frame, across all channels.
func (e *CELTEncoder) FrameSamples() int { return e.frameSamples }

// PacketSize returns the exact number of bytes per encoded packet, including TOC.
func (e *CELTEncoder) PacketSize() int { return e.packetSize }

// Reset discards prediction and overlap history, retaining the configuration.
func (e *CELTEncoder) Reset() {
	e.state = celtFrameEncoder{analysis: celtAnalysisState{upsample: e.state.analysis.upsample, pitch: celtPrefilterState{enabled: true}}}
	e.transient = celtTransientDetector{}
}

// Encode encodes exactly FrameSamples interleaved PCM samples into dst.
// It returns PacketSize bytes on success. On error, dst and history are unchanged.
func (e *CELTEncoder) Encode(dst []byte, src []int16) (int, error) {
	if e.packetSize == 0 || len(src) != e.frameSamples {
		return 0, errors.New("opus: invalid CELT encoder frame")
	}
	if len(dst) < e.packetSize {
		return 0, io.ErrShortBuffer
	}
	// Short blocks need enough bits to describe the time-domain detail.
	// Below 16 kbit/s per channel prefer the more efficient long blocks.
	next := e.transient
	channels := 1 + int(e.toc>>2&1)
	transient := next.detect(src, channels) && e.packetSize >= 40*channels
	if err := e.state.encode(dst[:e.packetSize], e.toc, src, transient); err != nil {
		return 0, err
	}
	e.transient = next
	return e.packetSize, nil
}
