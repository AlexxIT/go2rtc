package webrtc

import (
	"time"

	"github.com/pion/rtp"
)

const (
	// reorderMaxPackets and reorderMaxWait limit how long a missing packet
	// holds the packets after it.
	reorderMaxPackets = 512
	reorderMaxWait    = 500 * time.Millisecond

	// reorderMaxJump is the largest sequence gap taken as loss. A larger one
	// is a new sequence.
	reorderMaxJump = 4096
)

// reorderBuffer puts RTP packets back in sequence order. It adds no delay
// while packets arrive in order.
type reorderBuffer struct {
	started bool
	next    uint16
	held    map[uint16]*rtp.Packet
	since   time.Time // when the wait for next started
}

// push takes a packet and returns the packets that are ready, in order.
func (r *reorderBuffer) push(packet *rtp.Packet, now time.Time) (ready []*rtp.Packet) {
	seq := packet.SequenceNumber

	if !r.started {
		r.started = true
		r.next = seq
		r.held = map[uint16]*rtp.Packet{}
	}

	gap := int(int16(seq - r.next))
	if gap > reorderMaxJump || gap < -reorderMaxJump {
		for len(r.held) > 0 {
			ready = r.skip(ready)
		}
		r.next = seq
		gap = 0
	}

	switch {
	case gap < 0:
		return ready // a duplicate, or later than the wait
	case gap == 0:
		r.next++
		ready = r.drain(append(ready, packet))
		r.since = now
		return ready
	}

	if len(r.held) == 0 {
		r.since = now
	}
	r.held[seq] = packet

	if len(r.held) >= reorderMaxPackets || now.Sub(r.since) >= reorderMaxWait {
		ready = r.skip(ready)
		r.since = now
	}
	return ready
}

// drain appends the held packets that follow next without a gap.
func (r *reorderBuffer) drain(ready []*rtp.Packet) []*rtp.Packet {
	for {
		packet, ok := r.held[r.next]
		if !ok {
			return ready
		}
		delete(r.held, r.next)
		ready = append(ready, packet)
		r.next++
	}
}

// skip gives up on the missing packet and goes on from the oldest held one.
func (r *reorderBuffer) skip(ready []*rtp.Packet) []*rtp.Packet {
	oldest := -1
	for seq := range r.held {
		if gap := int(seq - r.next); oldest < 0 || gap < oldest {
			oldest = gap
		}
	}
	if oldest < 0 {
		return ready
	}
	r.next += uint16(oldest)
	return r.drain(ready)
}
