// Package stream publishes encoded frames in decoding order and retains a
// bounded GOP for subscribers joining a live source.
package stream

import (
	"errors"
	"math"
	"sync"
	"time"
)

// Frame carries encoded media and optional codec-owned metadata. The source
// transfers immutable payload and metadata to Publish. Subscribers share
// those references and may keep a Frame after receiving later frames.
type Frame struct {
	Payload   []byte
	Timestamp uint32

	// Generation changes after a break in decoding continuity.
	// ClockGeneration changes only when the producer resets the clock.
	Generation      uint64
	ClockGeneration uint64

	// Discardable is set by the codec only when the whole frame can be
	// omitted without affecting later decoding or losing required state.
	Discardable bool

	Metadata any
}

// Limits bounds a cached GOP. MaxBytes counts encoded payload bytes and
// also sets each consumer's live backlog byte budget.
// MaxDuration is the presentation-time span in source clock ticks and
// must be less than half a 32-bit timestamp cycle.
type Limits struct {
	MaxBytes    int
	MaxFrames   int
	MaxDuration uint32
}

// Stream serves one source. A single producer supplies frames in decoding
// order. Subscription, publication, and invalidation serialize on one lock.
type Stream struct {
	mu              sync.Mutex
	limits          Limits
	gop             []Frame
	bytes           int
	minOffset       int64
	maxOffset       int64
	consumers       map[*Consumer]struct{}
	generation      uint64
	clockGeneration uint64

	keyframeRequester func()
	keyframeTimer     *time.Timer
	lastKeyframe      time.Time
	keyframeRunning   bool
	explicitKeyframe  bool
	autoKeyframes     int
}

// New creates a stream with positive limits for all three GOP bounds.
func New(limits Limits) (*Stream, error) {
	if limits.MaxBytes <= 0 || limits.MaxFrames <= 0 ||
		limits.MaxDuration == 0 || limits.MaxDuration > math.MaxInt32 {
		return nil, errors.New("stream: invalid GOP limits")
	}
	return &Stream{limits: limits, consumers: make(map[*Consumer]struct{})}, nil
}

// Consumer receives the cached GOP followed by live frames. Its channel is
// closed if it falls behind. A new subscription can replay an available GOP
// as a new decoding session.
type Consumer struct {
	stream *Stream
	queue  chan Frame

	// The stream lock guards delivery state. The channel starts with a
	// replay prefix. The ring accounts for payload bytes of live frames
	// in its tail, even as the receiver drains the channel concurrently.
	waiting   bool
	liveSizes []int
	liveHead  int
	liveCount int
	liveBytes int
}

// Frames returns the consumer's bounded receive queue.
func (c *Consumer) Frames() <-chan Frame { return c.queue }

// Close detaches the consumer and releases its queued frames.
func (c *Consumer) Close() {
	s := c.stream
	s.mu.Lock()
	if _, ok := s.consumers[c]; ok {
		s.detach(c)
		s.updateKeyframeTimer()
	}
	s.mu.Unlock()
}

// Subscribe enqueues the current GOP and registers for live frames atomically.
// queueSize is the number of additional live frame slots. The replay and
// live backlog each have a separate limits.MaxBytes payload budget. If the
// cache is empty, delivery starts at the next independently usable frame.
func (s *Stream) Subscribe(queueSize int) (*Consumer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if queueSize <= 0 || queueSize > math.MaxInt-len(s.gop) {
		return nil, errors.New("stream: invalid live queue size")
	}
	c := &Consumer{
		stream:    s,
		queue:     make(chan Frame, len(s.gop)+queueSize),
		waiting:   len(s.gop) == 0,
		liveSizes: make([]int, queueSize),
	}
	// The channel is private and has a reserved slot for every replay frame.
	for _, frame := range s.gop {
		c.queue <- frame
	}
	s.consumers[c] = struct{}{}
	if c.waiting {
		s.queueKeyframeRequest(false)
	}
	return c, nil
}

// Publish transfers an immutable frame to the stream. The codec decides
// whether startsGOP is true. Cache overflow leaves live delivery intact.
// A consumer that exceeds its live frame or byte budget is detached. A
// waiting consumer with an oversized start frame keeps waiting.
func (s *Stream) Publish(frame Frame, startsGOP bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	frame.Generation, frame.ClockGeneration = s.generation, s.clockGeneration
	if startsGOP {
		s.clearGOP()
	}
	if startsGOP || len(s.gop) != 0 {
		s.cache(frame)
	}

	for c := range s.consumers {
		if c.waiting && !startsGOP {
			continue
		}
		if c.waiting && len(frame.Payload) > s.limits.MaxBytes {
			continue
		}
		if !c.enqueue(frame, s.limits.MaxBytes) {
			s.detach(c)
		}
	}
	if startsGOP {
		// If the IDR exceeded the cache budget, keep the current waiting
		// attempts. Oversized responses must not renew retries forever.
		s.updateKeyframeTimer()
	}
}

func (c *Consumer) enqueue(frame Frame, maxBytes int) bool {
	// A receiver always removes from the front. If fewer frames remain than
	// the number of tracked live frames, the replay prefix has drained too.
	queued := len(c.queue)
	if queued == 0 {
		c.liveCount, c.liveBytes = 0, 0
	} else {
		for c.liveCount > queued {
			c.liveBytes -= c.liveSizes[c.liveHead]
			c.liveHead++
			if c.liveHead == len(c.liveSizes) {
				c.liveHead = 0
			}
			c.liveCount--
		}
	}
	size := len(frame.Payload)
	if c.liveCount == len(c.liveSizes) || size > maxBytes-c.liveBytes {
		return false
	}
	select {
	case c.queue <- frame:
		tail := c.liveHead + c.liveCount
		if tail >= len(c.liveSizes) {
			tail -= len(c.liveSizes)
		}
		c.liveSizes[tail] = size
		c.liveCount++
		c.liveBytes += size
		c.waiting = false
		return true
	default:
		return false
	}
}

// Invalidate discards the cached GOP and queued frames after picture loss or
// source reset. Consumers wait for the next usable start. A receiver can
// finish reading a frame concurrently with the drain and retain it safely.
func (s *Stream) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.invalidate()
}

// ResetClock invalidates decoding continuity and starts a new timestamp
// domain. Call it when the producer knows the source clock has restarted.
func (s *Stream) ResetClock() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.clockGeneration++
	s.invalidate()
}

func (s *Stream) invalidate() {
	s.generation++
	s.clearGOP()
	for c := range s.consumers {
		c.waiting = true
		c.drain()
	}
	s.queueKeyframeRequest(false)
}

func (s *Stream) cache(frame Frame) {
	var offset int64
	if len(s.gop) != 0 {
		// RFC 3550 §5.1 permits non-monotonic sampling timestamps in
		// transmission order. Use signed deltas to handle wrap and measure
		// the span in presentation time without sorting the frames.
		offset = int64(int32(frame.Timestamp - s.gop[0].Timestamp))
	}
	s.minOffset = min(s.minOffset, offset)
	s.maxOffset = max(s.maxOffset, offset)
	if len(s.gop) >= s.limits.MaxFrames || len(frame.Payload) > s.limits.MaxBytes-s.bytes ||
		s.maxOffset-s.minOffset > int64(s.limits.MaxDuration) {
		s.clearGOP()
		return
	}
	s.gop = append(s.gop, frame)
	s.bytes += len(frame.Payload)
}

func (s *Stream) clearGOP() {
	clear(s.gop)
	s.gop = s.gop[:0]
	s.bytes, s.minOffset, s.maxOffset = 0, 0, 0
}

func (s *Stream) detach(c *Consumer) {
	delete(s.consumers, c)
	close(c.queue)
	c.drain()
	c.liveSizes = nil
}

func (c *Consumer) drain() {
	c.liveHead, c.liveCount, c.liveBytes = 0, 0, 0
	for len(c.queue) != 0 {
		select {
		case <-c.queue:
		default:
			return
		}
	}
}
