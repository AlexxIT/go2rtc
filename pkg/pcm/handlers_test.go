package pcm

import (
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestRepackG711LargePackets(t *testing.T) {
	for _, zeroTS := range []bool{false, true} {
		var sizes []int
		h := RepackG711(zeroTS, 1024, func(p *rtp.Packet) {
			n := len(sizes)
			var ts uint32
			if !zeroTS {
				ts = uint32(n * 1024)
			}
			if len(p.Payload) != 1024 || p.SequenceNumber != uint16(n) || p.Timestamp != ts {
				t.Errorf("packet %d: size=%d seq=%d ts=%d", n, len(p.Payload), p.SequenceNumber, p.Timestamp)
			}
			sizes = append(sizes, len(p.Payload))
		})
		h(&rtp.Packet{Payload: make([]byte, 3073)})
		if len(sizes) != 3 {
			t.Fatalf("packets: %d", len(sizes))
		}
		h(&rtp.Packet{Payload: make([]byte, 1023)})
		if len(sizes) != 4 {
			t.Fatalf("packets: %d", len(sizes))
		}
	}
}

func TestRepackG711Concurrent(t *testing.T) {
	var mu sync.Mutex
	var seq []uint16
	h := RepackG711(false, 1024, func(p *rtp.Packet) { mu.Lock(); seq = append(seq, p.SequenceNumber); mu.Unlock() })
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h(&rtp.Packet{Payload: make([]byte, 2048)}) }()
	}
	wg.Wait()
	if len(seq) != 16 {
		t.Fatalf("packets: %d", len(seq))
	}
	for i, v := range seq {
		if v != uint16(i) {
			t.Fatalf("packet %d: sequence %d", i, v)
		}
	}
}

func TestBytesPerRTPTickG722(t *testing.T) {
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	if BytesPerFrame(wide) != 0 || BytesPerRTPTick(wide) != 1 {
		t.Fatal("G.722 is not a PCM frame format")
	}
	if got := BytesPerDuration(wide, 20*time.Millisecond); got != 160 {
		t.Fatalf("20 ms of G.722: got %d bytes, want 160", got)
	}
}
