package core

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestReceiverReplaceKeepsTimeline(t *testing.T) {
	tests := []struct {
		name  string
		first uint32 // first timestamp of the new source
	}{
		{"restarts from zero", 0},
		{"jumps back", 1_000_000},
		{"jumps ahead", 3_000_000_000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const start = 2_000_000
				codec := &Codec{ClockRate: 90000}

				var got []uint32
				old := NewReceiver(nil, codec)
				old.AppendChild(&Node{Input: func(packet *Packet) {
					got = append(got, packet.Timestamp)
				}})

				send := func(r *Receiver, ts uint32) {
					packet := &Packet{}
					packet.Timestamp = ts
					r.Input(packet)
					if packet.Timestamp != ts {
						t.Fatal("source packet was modified")
					}
				}

				send(old, start)
				time.Sleep(time.Second)
				send(old, start+90000)

				// the source is away for 10 seconds
				time.Sleep(10 * time.Second)
				track := NewReceiver(nil, codec)
				old.Replace(track)

				send(track, tt.first)
				send(track, tt.first) // next packet of the same frame
				time.Sleep(time.Second)
				send(track, tt.first+90000)

				for i, seconds := range []uint32{0, 1, 11, 11, 12} {
					if want := start + seconds*90000; got[i] != want {
						t.Fatalf("packet %d: timestamp = %d, want %d", i, got[i], want)
					}
				}
			})
		})
	}
}

func TestReceiverSpliceNeverGoesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var last uint32
		r := NewReceiver(nil, &Codec{ClockRate: 90000})
		r.AppendChild(&Node{Input: func(packet *Packet) { last = packet.Timestamp }})

		// a source that sent a backlog is ahead of the wall clock
		packet := &Packet{}
		r.Input(packet)
		packet.Timestamp = 5 * 90000
		r.Input(packet)

		r.Splice()
		packet.Timestamp = 0
		r.Input(packet)

		if last <= 5*90000 {
			t.Fatalf("timestamp went back to %d", last)
		}
	})
}
