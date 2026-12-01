package stream

import (
	"errors"
	"math"
)

// Clock unwraps a 32-bit sampling clock relative to its first timestamp.
// Consecutive samples must be less than half a cycle apart. Presentation
// timestamps may move backwards in decoding order (RFC 3550 §5.1).
// Use a fresh Clock on a change of ClockGeneration.
type Clock struct {
	last    uint32
	ticks   int64
	started bool
}

func (c *Clock) Unwrap(timestamp uint32) (int64, error) {
	if !c.started {
		c.last, c.started = timestamp, true
		return 0, nil
	}
	delta := int64(int32(timestamp - c.last))
	if delta == math.MinInt32 ||
		(delta > 0 && c.ticks > math.MaxInt64-delta) ||
		(delta < 0 && c.ticks < math.MinInt64-delta) {
		return 0, errors.New("stream: ambiguous sampling clock transition")
	}
	c.ticks += delta
	c.last = timestamp
	return c.ticks, nil
}
