package webrtc

import (
	"time"

	"github.com/pion/rtp"
)

// reorderBuffer restores RTP sequence order for a remote track and holds
// packets behind a gap for up to maxDelay, so that NACK retransmissions and
// late (reordered) packets can still be used. Without it, any packet that
// does not arrive in order is lost for the depacketizer, and the H.264
// decoder shows corruption until the next keyframe.
type reorderBuffer struct {
	maxDelay time.Duration
	maxSize  int

	started  bool
	next     uint16
	pkts     map[uint16]*rtp.Packet
	gapSince time.Time

	// counters (packets)
	filled int // gaps closed by a late or retransmitted packet
	lost   int // packets given up after maxDelay / maxSize
	late   int // duplicates or packets arriving after their gap was skipped
}

func newReorderBuffer(maxDelay time.Duration, maxSize int) *reorderBuffer {
	return &reorderBuffer{
		maxDelay: maxDelay,
		maxSize:  maxSize,
		pkts:     make(map[uint16]*rtp.Packet),
	}
}

func (b *reorderBuffer) push(p *rtp.Packet, now time.Time, out func(*rtp.Packet)) {
	seq := p.SequenceNumber

	if !b.started {
		b.started = true
		b.next = seq
	}

	diff := int16(seq - b.next)

	switch {
	case diff > 3000 || diff < -3000:
		// stream discontinuity (sender restart): drop the buffer and resync
		b.lost += len(b.pkts)
		clear(b.pkts)
		b.gapSince = time.Time{}
		b.next = seq + 1
		out(p)
		return

	case diff < 0:
		b.late++
		return

	case diff == 0:
		if len(b.pkts) > 0 {
			b.filled++
		}
		b.next++
		out(p)
		b.flush(out)

	default: // diff > 0: a gap in front of this packet
		if _, ok := b.pkts[seq]; ok {
			b.late++
			return
		}
		b.pkts[seq] = p
		if b.gapSince.IsZero() {
			b.gapSince = now
		}
	}

	// give up on a gap that is too old or a buffer that is too big
	for len(b.pkts) > 0 && (now.Sub(b.gapSince) > b.maxDelay || len(b.pkts) > b.maxSize) {
		first, ok := b.lowest()
		if !ok {
			break
		}
		b.lost += int(uint16(first - b.next))
		b.next = first
		b.flush(out)
		if len(b.pkts) > 0 {
			b.gapSince = now
		}
	}
}

// flush outputs consecutive buffered packets starting at b.next
func (b *reorderBuffer) flush(out func(*rtp.Packet)) {
	for {
		p, ok := b.pkts[b.next]
		if !ok {
			break
		}
		delete(b.pkts, b.next)
		b.next++
		out(p)
	}
	if len(b.pkts) == 0 {
		b.gapSince = time.Time{}
	}
}

// lowest returns the buffered sequence number closest after b.next
func (b *reorderBuffer) lowest() (uint16, bool) {
	var best uint16
	var bestDiff = -1
	for seq := range b.pkts {
		d := int(uint16(seq - b.next))
		if bestDiff < 0 || d < bestDiff {
			best, bestDiff = seq, d
		}
	}
	return best, bestDiff >= 0
}
