package webrtc

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func pkt(seq uint16) *rtp.Packet {
	return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq}, Payload: []byte{1}}
}

func run(b *reorderBuffer, now time.Time, seqs ...uint16) (got []uint16) {
	for _, s := range seqs {
		b.push(pkt(s), now, func(p *rtp.Packet) { got = append(got, p.SequenceNumber) })
	}
	return
}

func eq(t *testing.T, got, want []uint16) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestReorderInOrder(t *testing.T) {
	b := newReorderBuffer(300*time.Millisecond, 512)
	eq(t, run(b, time.Now(), 1, 2, 3), []uint16{1, 2, 3})
}

func TestReorderSwap(t *testing.T) {
	b := newReorderBuffer(300*time.Millisecond, 512)
	eq(t, run(b, time.Now(), 1, 3, 4, 2, 5), []uint16{1, 2, 3, 4, 5})
	if b.filled != 1 || b.lost != 0 {
		t.Fatalf("filled=%d lost=%d", b.filled, b.lost)
	}
}

func TestReorderWrap(t *testing.T) {
	b := newReorderBuffer(300*time.Millisecond, 512)
	eq(t, run(b, time.Now(), 65534, 0, 65535, 1), []uint16{65534, 65535, 0, 1})
}

func TestReorderTimeoutSkipsGap(t *testing.T) {
	b := newReorderBuffer(300*time.Millisecond, 512)
	t0 := time.Now()
	var got []uint16
	out := func(p *rtp.Packet) { got = append(got, p.SequenceNumber) }
	b.push(pkt(1), t0, out)
	b.push(pkt(3), t0, out)                           // 2 missing
	b.push(pkt(4), t0.Add(100*time.Millisecond), out) // still waiting
	eq(t, got, []uint16{1})
	b.push(pkt(5), t0.Add(400*time.Millisecond), out) // gap too old -> skip 2
	eq(t, got, []uint16{1, 3, 4, 5})
	if b.lost != 1 {
		t.Fatalf("lost=%d", b.lost)
	}
	b.push(pkt(2), t0.Add(500*time.Millisecond), out) // too late
	if b.late != 1 {
		t.Fatalf("late=%d", b.late)
	}
}

func TestReorderMaxSize(t *testing.T) {
	b := newReorderBuffer(time.Hour, 3)
	eq(t, run(b, time.Now(), 1, 3, 4, 5, 6), []uint16{1, 3, 4, 5, 6})
}

func TestReorderDiscontinuity(t *testing.T) {
	b := newReorderBuffer(300*time.Millisecond, 512)
	eq(t, run(b, time.Now(), 10, 12, 20000, 20001), []uint16{10, 20000, 20001})
}
