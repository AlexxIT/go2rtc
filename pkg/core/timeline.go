package core

import (
	"sync"
	"time"
)

// timeline keeps the timestamps of a track continuous when its source is
// replaced. A new source starts from its own, unrelated timestamp, but the
// consumers of the track keep their session and can't know about it. Without
// the correction they would lose the sync between audio and video.
type timeline struct {
	mu sync.Mutex

	started bool
	spliced bool // next packet belongs to a new source

	first   uint32    // first timestamp of the track
	time    time.Time // arrival time of the first packet
	last    uint32    // last timestamp sent to the consumers
	elapsed int64     // ticks between first and last
	offset  uint32    // added to every timestamp of the current source
}

// adjust returns the timestamp for the consumers.
func (t *timeline) adjust(timestamp, clockRate uint32) uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !t.started {
		t.started = true
		t.first = timestamp
		t.last = timestamp
		t.time = time.Now()
	}

	if t.spliced {
		t.spliced = false
		// Continue at the real time, so the gap has its real length. Measure
		// from the first packet, so errors don't add up with every new source.
		elapsed := int64(time.Since(t.time).Seconds() * float64(clockRate))
		// A source may run ahead of the real time, but never go back.
		elapsed = max(elapsed, t.elapsed+1)
		t.offset = t.first + uint32(elapsed) - timestamp
	}

	timestamp += t.offset
	t.elapsed += int64(int32(timestamp - t.last))
	t.last = timestamp
	return timestamp
}

// splice makes the next packet continue the timeline of the previous ones.
func (t *timeline) splice() {
	t.mu.Lock()
	t.spliced = t.started
	t.mu.Unlock()
}

// moveTo hands the timeline over to the receiver of a new source.
func (t *timeline) moveTo(dst *timeline) {
	t.mu.Lock()
	defer t.mu.Unlock()
	dst.mu.Lock()
	defer dst.mu.Unlock()

	if !t.started {
		return
	}
	dst.started, dst.spliced = true, true
	dst.first, dst.time = t.first, t.time
	dst.last, dst.elapsed = t.last, t.elapsed
}
