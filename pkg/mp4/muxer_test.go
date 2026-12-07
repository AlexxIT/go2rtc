package mp4

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
)

func TestMuxerFLACDuration(t *testing.T) {
	const rate = 8000
	var m Muxer
	m.AddTrack(&core.Codec{Name: core.CodecFLAC, ClockRate: rate, Channels: 1})

	var want uint64
	h := pcm.FLACEncoder(core.CodecPCMA, rate, func(p *rtp.Packet) {
		m.GetPayload(0, p)
		if got := m.dts[0]; got != want {
			t.Fatalf("DTS: got %d, want %d", got, want)
		}
		if got := m.pts[0]; got != p.Timestamp {
			t.Fatalf("PTS: got %d, want %d", got, p.Timestamp)
		}
	})
	for _, n := range []int{160, 32768, 8001, 8000, 1} {
		p := &rtp.Packet{Payload: make([]byte, n)}
		p.Timestamp = uint32(want)
		want += uint64(n)
		h(p)
	}

	// An unrecognized frame still uses the original timestamp fallback.
	p := &rtp.Packet{Payload: []byte{0}}
	p.Timestamp = m.pts[0] + rate + 1
	m.GetPayload(0, p)
	want += rate/1000 + 1
	if got := m.dts[0]; got != want {
		t.Fatalf("fallback DTS: got %d, want %d", got, want)
	}
}
