package h264

import (
	"github.com/AlexxIT/go2rtc/pkg/v2/stream"
	"github.com/pion/rtp"
)

// Source runs the H.264 input pipeline once and shares its owned access units.
// Push, Flush, and Reset belong to one producer goroutine. Subscribe and
// consumer operations may run concurrently with that producer.
type Source struct {
	input  *RTPStream
	output *stream.Stream
}

// NewSource creates a cached RTP source. GOP duration is in 90 kHz ticks
// (RFC 6184 §5.1). A nil parser creates a private parameter-set cache.
func NewSource(parser *Parser, limits stream.Limits) (*Source, error) {
	output, err := stream.New(limits)
	if err != nil {
		return nil, err
	}
	input := RTPDepay(parser, func(au AccessUnit) {
		// H.264 §7.4.1.2.1 requires active sets before use. The normalizer
		// includes the referenced pair in each configured IDR. A missing
		// configuration also prevents extending an independently usable GOP.
		if !au.HasParameterSets {
			output.Invalidate()
			return
		}
		output.Publish(stream.Frame{
			Payload:     au.AVCC,
			Timestamp:   au.Timestamp,
			Discardable: au.Discardable,
			Metadata:    au,
		}, au.RandomAccess == IDR)
	})
	input.assembler.onDrop = output.Invalidate
	return &Source{input: input, output: output}, nil
}

// SetIgnoreMarker enables bitstream/timestamp framing for cameras with
// premature markers. Set it from the producer goroutine.
func (s *Source) SetIgnoreMarker(ignore bool) { s.input.IgnoreMarker = ignore }

// Push processes one incoming RTP packet.
func (s *Source) Push(packet *rtp.Packet) error { return s.input.Push(packet) }

// Flush emits a complete pending picture and invalidates after unfinished
// fragments or other detected damage.
func (s *Source) Flush() error { return s.input.Flush() }

// Reset discards cached and queued frames and waits for a new configured IDR.
// Parsed parameter sets are retained for the same source.
func (s *Source) Reset() { s.input.Reset() }

// ResetClock restarts input synchronization and marks a new clock domain
// on published frames. Use Reset when the RTP timestamp clock continues.
func (s *Source) ResetClock() {
	s.input.reset()
	s.output.ResetClock()
}

// Subscribe attaches atomically to the cached GOP and then to live frames.
// queueSize reserves additional live frame slots. Each Frame's Metadata
// contains its H.264 AccessUnit.
func (s *Source) Subscribe(queueSize int) (*stream.Consumer, error) {
	return s.output.Subscribe(queueSize)
}

// SetKeyframeRequester installs the producer-specific keyframe request
// function. See [stream.Stream.SetKeyframeRequester].
func (s *Source) SetKeyframeRequester(request func()) { s.output.SetKeyframeRequester(request) }

// RequestKeyframe coalesces an asynchronous request with other consumers
// of the same source. See [stream.Stream.RequestKeyframe].
func (s *Source) RequestKeyframe() { s.output.RequestKeyframe() }
