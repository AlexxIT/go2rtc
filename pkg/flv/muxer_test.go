package flv

import (
	"fmt"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func tagTimeMS(tag []byte) uint32 {
	return uint32(tag[4])<<16 | uint32(tag[5])<<8 | uint32(tag[6]) | uint32(tag[7])<<24
}

// A first packet at timestamp 0 must still latch the baseline, so later packets
// keep real timestamps instead of re-baselining to 0.
func TestPayloaderFirstPacketZeroTimestamp(t *testing.T) {
	m := &Muxer{}
	pay := m.GetPayloader(&core.Codec{Name: core.CodecH264, ClockRate: 90000})

	idr := []byte{0, 0, 0, 1, 0x65}    // AVCC IDR (keyframe)
	pframe := []byte{0, 0, 0, 1, 0x41} // AVCC non-keyframe

	// 15 fps @ 90 kHz = 6000 ticks/frame
	cases := []struct {
		ts      uint32
		payload []byte
		wantMS  uint32
	}{
		{0, idr, 0},
		{6000, pframe, 66}, // old ts0 == 0 sentinel wrongly re-baselined here
		{12000, pframe, 133},
		{18000, pframe, 200},
	}
	for i, c := range cases {
		tag := pay(&rtp.Packet{Header: rtp.Header{Timestamp: c.ts}, Payload: c.payload})
		if want, got := c.wantMS, tagTimeMS(tag); got != want {
			t.Fatalf("tagTimeMS(tag) = %v, want %v; %s", got, want, fmt.Sprintf("packet %d", i))
		}
	}
}
