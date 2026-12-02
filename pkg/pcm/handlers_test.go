package pcm

import (
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestRepackG711LargePackets(t *testing.T) {
	for _, zeroTS := range []bool{false, true} {
		var sizes []int
		h := RepackG711(zeroTS, func(p *rtp.Packet) {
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
	h := RepackG711(false, func(p *rtp.Packet) { mu.Lock(); seq = append(seq, p.SequenceNumber); mu.Unlock() })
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

func TestTranscodeTimestamps(t *testing.T) {
	for _, tc := range []struct {
		src, dst      core.Codec
		input, output int
		ticks         uint32
	}{
		{core.Codec{Name: core.CodecPCM, ClockRate: 16000}, core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, 640, 160, 160},
		{core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, core.Codec{Name: core.CodecPCML, ClockRate: 16000}, 160, 640, 320},
		{core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2}, core.Codec{Name: core.CodecPCM, ClockRate: 8000}, 640, 320, 160},
		{core.Codec{Name: core.CodecPCM, ClockRate: 8000}, core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2}, 320, 640, 160},
	} {
		var ts uint32
		var count int
		h := TranscodeHandler(&tc.dst, &tc.src, func(p *rtp.Packet) {
			count++
			if p.Timestamp != ts || len(p.Payload) != tc.output*count {
				t.Fatalf("%v to %v: ts=%d bytes=%d", tc.src, tc.dst, p.Timestamp, len(p.Payload))
			}
			ts += tc.ticks * uint32(count)
		})
		h(&rtp.Packet{})
		for i := 1; i <= 3; i++ {
			h(&rtp.Packet{Payload: make([]byte, tc.input*i)})
		}
		if count != 3 {
			t.Fatalf("packets: %d", count)
		}
	}
}
