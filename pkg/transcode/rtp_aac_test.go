package transcode

import (
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestAACEncodeRTP(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	dst := autoAAC(src)
	if dst == nil {
		t.Fatal("missing AAC output")
	}
	dst.PayloadType = 97

	decoder, err := aac.NewDecoder(aac.LCConfig(dst))
	if err != nil {
		t.Fatal(err)
	}

	var count int
	h := Handler(dst, src, func(p *rtp.Packet) {
		if p.Version != 2 || !p.Marker || p.PayloadType != 97 ||
			p.SequenceNumber != uint16(count) || p.Timestamp != uint32(count*aac.AUTime) {
			t.Fatalf("unexpected RTP header: %+v", p.Header)
		}
		if len(p.Payload) < 4 || binary.BigEndian.Uint16(p.Payload) != 16 ||
			int(binary.BigEndian.Uint16(p.Payload[2:])>>3) != len(p.Payload)-4 {
			t.Fatal("invalid AAC AU header")
		}
		samples, err := decoder.Decode(nil, p.Payload[4:])
		if err != nil || len(samples) != aac.AUTime {
			t.Fatalf("invalid AAC access unit: %v", err)
		}
		count++
	})
	if h == nil || !CanTranscode(dst, src) || Bytes(dst, src) != nil {
		t.Fatal("unexpected RTP AAC capability")
	}

	// The first packet is shorter than one AAC frame. The second completes
	// two frames, both of which must be emitted with their own RTP headers.
	h(&rtp.Packet{Payload: make([]byte, 160)})
	if count != 0 {
		t.Fatal("partial AAC frame emitted")
	}
	h(&rtp.Packet{Payload: make([]byte, 2*aac.AUTime-160)})
	if count != 2 {
		t.Fatalf("got %d AAC packets, want 2", count)
	}
}
