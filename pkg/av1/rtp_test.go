package av1

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/pion/rtp"
)

// obu builds an OBU with obu_has_size_field set (low overhead bitstream format).
func obu(obuType byte, payload []byte) []byte {
	b := []byte{obuType<<3 | 0x02}
	n := len(payload)
	for {
		c := byte(n & 0x7f)
		n >>= 7
		if n != 0 {
			b = append(b, c|0x80)
		} else {
			b = append(b, c)
			break
		}
	}
	return append(b, payload...)
}

func TestRTPPayDepayRoundTrip(t *testing.T) {
	// sequence header + large frame, so the frame is fragmented across packets
	tu := append(obu(1, []byte{0x00, 0x00, 0x00, 0x02, 0xaf, 0xff, 0x9b, 0x5f, 0x30, 0x08}),
		obu(6, bytes.Repeat([]byte{0x5a}, 5000))...)

	var packets []*rtp.Packet
	pay := RTPPay(1200, func(p *rtp.Packet) {
		if p.MarshalSize() > 1200 {
			t.Fatalf("packet size %d > 1200", p.MarshalSize())
		}
		packets = append(packets, p)
	})
	pay(&rtp.Packet{Header: rtp.Header{Version: h264.RTPPacketVersionAVC, Timestamp: 1234}, Payload: tu})

	if len(packets) < 2 {
		t.Fatalf("expected fragmentation, got %d packets", len(packets))
	}
	if !packets[len(packets)-1].Marker {
		t.Fatal("last packet must have marker")
	}

	var out []*rtp.Packet
	depay := RTPDepay(func(p *rtp.Packet) { out = append(out, p) })
	for _, p := range packets {
		depay(p)
	}

	if len(out) != 1 {
		t.Fatalf("expected 1 temporal unit, got %d", len(out))
	}
	if out[0].Timestamp != 1234 {
		t.Fatalf("timestamp %d", out[0].Timestamp)
	}
	if !bytes.Equal(tu, out[0].Payload) {
		t.Fatal("payload mismatch after round trip")
	}
}

func TestRTPDepayDropsOnSequenceGap(t *testing.T) {
	tu := obu(6, bytes.Repeat([]byte{0x5a}, 5000))

	var packets []*rtp.Packet
	pay := RTPPay(1200, func(p *rtp.Packet) { packets = append(packets, p) })
	pay(&rtp.Packet{Header: rtp.Header{Version: h264.RTPPacketVersionAVC}, Payload: tu})
	if len(packets) < 3 {
		t.Fatalf("expected >2 packets, got %d", len(packets))
	}

	var out []*rtp.Packet
	depay := RTPDepay(func(p *rtp.Packet) { out = append(out, p) })
	for i, p := range packets {
		if i == 1 {
			continue // lose one packet
		}
		depay(p)
	}
	if len(out) != 0 {
		t.Fatalf("expected drop on gap, got %d units", len(out))
	}

	// the next temporal unit must decode cleanly after the loss
	packets = packets[:0]
	pay(&rtp.Packet{Header: rtp.Header{Version: h264.RTPPacketVersionAVC}, Payload: tu})
	for _, p := range packets {
		depay(p)
	}
	if len(out) != 1 || !bytes.Equal(tu, out[0].Payload) {
		t.Fatalf("expected recovery on next temporal unit, got %d units", len(out))
	}
}
