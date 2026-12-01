package stream

import (
	"math"
	"sync"
	"testing"
)

func newTestStream(t testing.TB, limits Limits) *Stream {
	t.Helper()
	s, err := New(limits)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func subscribe(t testing.TB, s *Stream, n int) *Consumer {
	t.Helper()
	c, err := s.Subscribe(n)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func receive(t *testing.T, c *Consumer, timestamp uint32) Frame {
	t.Helper()
	select {
	case frame, ok := <-c.Frames():
		if !ok || frame.Timestamp != timestamp {
			t.Fatalf("got timestamp %d, open %v, want %d", frame.Timestamp, ok, timestamp)
		}
		return frame
	default:
		t.Fatalf("expected timestamp %d", timestamp)
		return Frame{}
	}
}

func TestGOPSpanAndReplacement(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 20, MaxFrames: 10, MaxDuration: 30})
	c := subscribe(t, s, 10)
	s.Publish(Frame{Timestamp: 15}, false)
	if len(c.queue) != 0 {
		t.Fatal("a dependent frame started an empty stream")
	}
	begin := uint32(math.MaxUint32 - 5)
	payload := []byte{1, 2}
	s.Publish(Frame{Timestamp: begin, Payload: payload}, true)
	s.Publish(Frame{Timestamp: 9}, false)         // +15 across wrap.
	s.Publish(Frame{Timestamp: begin - 8}, false) // A reordered sample.
	cached := subscribe(t, s, 10)
	if frame := receive(t, cached, begin); &frame.Payload[0] != &payload[0] {
		t.Fatal("cached payload was copied")
	}
	receive(t, cached, 9)
	receive(t, cached, begin-8)

	s.Publish(Frame{Timestamp: 30}, false) // Exceeds full presentation span.
	receive(t, c, begin)
	receive(t, c, 9)
	receive(t, c, begin-8)
	receive(t, c, 30)
	waiting := subscribe(t, s, 10)
	s.Publish(Frame{Timestamp: 31}, false)
	if len(waiting.queue) != 0 || s.bytes != 0 {
		t.Fatal("overflow left a usable GOP suffix")
	}
	s.Publish(Frame{Timestamp: 32}, true)
	receive(t, waiting, 32)
	s.Publish(Frame{Timestamp: 33}, true)
	latest := subscribe(t, s, 10)
	receive(t, latest, 33)
	if len(latest.queue) != 0 {
		t.Fatal("new GOP did not replace the previous one")
	}
}

func TestReplayLeavesRoomForLiveFrames(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 6, MaxFrames: 3, MaxDuration: 100})
	payload := []byte{1, 2}
	s.Publish(Frame{Timestamp: 1, Payload: payload}, true)
	s.Publish(Frame{Timestamp: 2, Payload: payload}, false)
	s.Publish(Frame{Timestamp: 3, Payload: payload}, false)

	before := subscribe(t, s, 2)
	s.Publish(Frame{Timestamp: 4, Payload: payload}, true)
	after := subscribe(t, s, 1)
	s.Publish(Frame{Timestamp: 5, Payload: make([]byte, 4)}, false)

	for ts := uint32(1); ts <= 5; ts++ {
		receive(t, before, ts)
	}
	receive(t, after, 4)
	receive(t, after, 5)

	// Consumed live frames release both their slots and their byte budget.
	s.Publish(Frame{Timestamp: 6, Payload: make([]byte, 6)}, false)
	receive(t, before, 6)
	receive(t, after, 6)
}

func TestLiveQueueByteLimit(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 6, MaxFrames: 8, MaxDuration: 100})
	s.Publish(Frame{Timestamp: 1, Payload: make([]byte, 4)}, true)
	slow := subscribe(t, s, 10)
	fast := subscribe(t, s, 10)
	receive(t, fast, 1)

	s.Publish(Frame{Timestamp: 2, Payload: make([]byte, 5)}, false)
	receive(t, fast, 2)
	s.Publish(Frame{Timestamp: 3, Payload: make([]byte, 2)}, false)
	receive(t, fast, 3)
	if _, ok := <-slow.Frames(); ok || slow.liveSizes != nil {
		t.Fatal("a byte-limited consumer retained its queued GOP or live frames")
	}

	waiting := subscribe(t, s, 2)
	s.Publish(Frame{Timestamp: 4, Payload: make([]byte, 7)}, true)
	if len(waiting.queue) != 0 || !waiting.waiting {
		t.Fatal("oversized start frame resumed a waiting consumer")
	}
	s.Publish(Frame{Timestamp: 5, Payload: make([]byte, 6)}, true)
	receive(t, waiting, 5)
}

func TestLiveQueueReclaimsBytesInDecodingOrder(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 6, MaxFrames: 8, MaxDuration: 100})
	publish := func(timestamp uint32, size int) {
		s.Publish(Frame{Timestamp: timestamp, Payload: make([]byte, size)}, timestamp == 1)
	}
	publish(1, 2)
	c := subscribe(t, s, 2)
	publish(2, 2)
	publish(3, 4)

	receive(t, c, 1)
	receive(t, c, 2)
	publish(4, 2)
	receive(t, c, 3)
	publish(5, 4)
	receive(t, c, 4)
	receive(t, c, 5)
}

func TestGOPByteAndFrameBounds(t *testing.T) {
	for _, tt := range []struct {
		name   string
		limits Limits
	}{
		{"bytes", Limits{MaxBytes: 3, MaxFrames: 2, MaxDuration: 100}},
		{"frames", Limits{MaxBytes: 10, MaxFrames: 1, MaxDuration: 100}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStream(t, tt.limits)
			payload := []byte{1, 2}
			s.Publish(Frame{Payload: payload}, true)
			s.Publish(Frame{Payload: payload}, false)
			if len(s.gop) != 0 || s.bytes != 0 {
				t.Fatal("overflow retained cached frames")
			}
			for _, old := range s.gop[:cap(s.gop)] {
				if old.Payload != nil {
					t.Fatal("overflow retained a payload reference")
				}
			}
		})
	}
}

func TestSlowConsumerAndInvalidation(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 10, MaxFrames: 8, MaxDuration: 100})
	slow := subscribe(t, s, 1)
	fast := subscribe(t, s, 8)
	s.Publish(Frame{Timestamp: 1}, true)
	s.Publish(Frame{Timestamp: 2}, false)
	if _, ok := <-slow.Frames(); ok {
		t.Fatal("overflow should close and drain the slow consumer's queue")
	}
	receive(t, fast, 1)
	receive(t, fast, 2)
	rejoined := subscribe(t, s, 8)
	receive(t, rejoined, 1)
	receive(t, rejoined, 2)

	s.Publish(Frame{Timestamp: 3}, false)
	s.Invalidate()
	s.Publish(Frame{Timestamp: 4}, false)
	if len(fast.queue) != 0 || len(rejoined.queue) != 0 {
		t.Fatal("invalidation should drain and pause the consumers")
	}
	s.Publish(Frame{Timestamp: 5}, true)
	receive(t, fast, 5)
	receive(t, rejoined, 5)
}

func TestFrameGenerations(t *testing.T) {
	s := newTestStream(t, Limits{MaxBytes: 10, MaxFrames: 8, MaxDuration: 100})
	c := subscribe(t, s, 4)
	s.Publish(Frame{Timestamp: math.MaxUint32}, true)
	first := receive(t, c, math.MaxUint32)
	s.Publish(Frame{Timestamp: 2}, true)
	next := receive(t, c, 2)
	if next.Generation != first.Generation || next.ClockGeneration != first.ClockGeneration {
		t.Fatal("a normal GOP replacement changed continuity")
	}

	s.Invalidate()
	s.Publish(Frame{Timestamp: 3}, true)
	recovered := receive(t, c, 3)
	if recovered.Generation == next.Generation || recovered.ClockGeneration != next.ClockGeneration {
		t.Fatal("picture loss should change only the decoding generation")
	}
	late := subscribe(t, s, 4)
	replay := receive(t, late, 3)
	if replay.Generation != recovered.Generation || replay.ClockGeneration != recovered.ClockGeneration {
		t.Fatal("replay did not retain the continuity of the published frame")
	}
	s.ResetClock()
	s.Publish(Frame{Timestamp: 1}, true)
	reset := receive(t, late, 1)
	if reset.Generation == recovered.Generation || reset.ClockGeneration == recovered.ClockGeneration {
		t.Fatal("a clock reset should change both generations")
	}
}

func TestConcurrentAttachmentKeepsDecodingOrder(t *testing.T) {
	const frames = 128
	s := newTestStream(t, Limits{MaxBytes: frames, MaxFrames: frames, MaxDuration: frames})
	s.Publish(Frame{Timestamp: 0}, true)

	var wg sync.WaitGroup
	start := make(chan struct{})
	consumers := make(chan *Consumer, 32)
	for range cap(consumers) {
		wg.Go(func() {
			<-start
			c, err := s.Subscribe(frames)
			if err != nil {
				t.Error(err)
				return
			}
			consumers <- c
		})
	}
	close(start)
	for ts := uint32(1); ts < frames; ts++ {
		s.Publish(Frame{Timestamp: ts}, false)
	}
	wg.Wait()
	close(consumers)
	for c := range consumers {
		for ts := uint32(0); ts < frames; ts++ {
			receive(t, c, ts)
		}
		if len(c.queue) != 0 {
			t.Fatal("duplicate frames after attach")
		}
		c.Close()
	}
}
