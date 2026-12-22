package webrtc

import (
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func pushAll(r *reorderBuffer, now time.Time, seqs ...uint16) (got []uint16) {
	for _, seq := range seqs {
		for _, p := range r.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq}}, now) {
			got = append(got, p.SequenceNumber)
		}
	}
	return got
}

func TestReorderBuffer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in, want []uint16
	}{
		{"in order", []uint16{1, 2, 3}, []uint16{1, 2, 3}},
		{"swapped", []uint16{1, 3, 2, 4}, []uint16{1, 2, 3, 4}},
		{"wrap", []uint16{65534, 0, 65535, 1}, []uint16{65534, 65535, 0, 1}},
		{"duplicate", []uint16{1, 2, 2, 1, 3}, []uint16{1, 2, 3}},
		{"two gaps", []uint16{1, 3, 5, 2, 4}, []uint16{1, 2, 3, 4, 5}},
		{"new sequence", []uint16{1, 3, 30000, 30001}, []uint16{1, 3, 30000, 30001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pushAll(&reorderBuffer{}, time.Unix(0, 0), tc.in...); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReorderBufferGivesUpAfterWait(t *testing.T) {
	r := &reorderBuffer{}
	start := time.Unix(0, 0)
	if got := pushAll(r, start, 1, 3, 4); !slices.Equal(got, []uint16{1}) {
		t.Fatalf("got %v before the wait", got)
	}
	if got := pushAll(r, start.Add(reorderMaxWait), 6); !slices.Equal(got, []uint16{3, 4}) {
		t.Fatalf("got %v after the wait, want 3 4", got)
	}
	// 2 is late. 5 has a wait of its own.
	if got := pushAll(r, start.Add(reorderMaxWait), 2, 5); !slices.Equal(got, []uint16{5, 6}) {
		t.Fatalf("got %v, want 5 6", got)
	}
}

func TestReorderBufferGivesUpWhenFull(t *testing.T) {
	r := &reorderBuffer{}
	now := time.Unix(0, 0)
	pushAll(r, now, 1)
	var got []uint16
	for i := range uint16(reorderMaxPackets) {
		got = append(got, pushAll(r, now, 3+i)...)
	}
	if len(got) != reorderMaxPackets || got[0] != 3 || len(r.held) != 0 {
		t.Fatalf("got %d packets, %d held", len(got), len(r.held))
	}
}
