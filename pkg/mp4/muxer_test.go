package mp4

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flac"
	"github.com/pion/rtp"
)

func TestMuxerFLACDuration(t *testing.T) {
	const rate = 8000
	var m Muxer
	m.AddTrack(&core.Codec{Name: core.CodecFLAC, ClockRate: rate, Channels: 1})

	var want uint64
	h := flac.Encoder(core.CodecPCMA, rate, 1, func(p *rtp.Packet) {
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

func TestMuxerFLACStereoDuration(t *testing.T) {
	const rate = 96000
	var m Muxer
	m.AddTrack(&core.Codec{Name: core.CodecFLAC, ClockRate: rate, Channels: 2})

	var want uint64
	h := flac.Encoder(core.CodecPCML, rate, 2, func(p *rtp.Packet) {
		m.GetPayload(0, p)
		if got := m.dts[0]; got != want {
			t.Fatalf("DTS: got %d, want %d", got, want)
		}
	})
	for _, n := range []int{1920, 1921, 960, 32768} {
		p := &rtp.Packet{Payload: make([]byte, n*4)}
		p.Timestamp = uint32(want)
		want += uint64(n)
		h(p)
	}
}

func TestMuxerMissingSPSFallbackDimensions(t *testing.T) {
	for _, tc := range []struct {
		name string
		box  []byte
	}{
		{name: core.CodecH264, box: []byte("avc1")},
		{name: core.CodecH265, box: []byte("hev1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Muxer
			m.AddTrack(&core.Codec{Name: tc.name, ClockRate: 90000})

			init, err := m.GetInit()
			if err != nil {
				t.Fatalf("GetInit: %v", err)
			}

			idx := bytes.Index(init, tc.box)
			if idx < 0 || idx+32 > len(init) {
				t.Fatalf("%s box not found in init segment", tc.box)
			}
			w := binary.BigEndian.Uint16(init[idx+28 : idx+30])
			h := binary.BigEndian.Uint16(init[idx+30 : idx+32])
			if w != 1920 || h != 1080 {
				t.Fatalf("%s dimensions = %dx%d, want 1920x1080", tc.box, w, h)
			}
		})
	}
}
