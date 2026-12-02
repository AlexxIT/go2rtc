package mpegts

import "testing"

func TestPESHeaderBounds(t *testing.T) {
	for _, b := range [][]byte{
		{0, 0, 1},                                           // short fixed header
		{0, 0, 1, 0xc0, 0, 0, 0x80, 0, 255},                 // header past packet
		{0, 0, 1, 0xc0, 0, 0, 0x80, 0x80, 0},                // missing PTS bytes
		{0, 0, 1, 0xc0, 0, 0, 0x80, 0xc0, 5, 0, 0, 0, 0, 0}, // missing DTS bytes
		{0, 0, 1, 0xc0, 0, 1, 0x80, 0, 0},                   // underflow in PES length
	} {
		d := NewDemuxer()
		d.reset()
		d.pos = byte(PacketSize - len(b))
		copy(d.buf[d.pos:], b)
		pes := &PES{StreamType: StreamTypePCMUTapo}
		d.pes = map[uint16]*PES{1: pes}
		if d.readPES(1, true) != nil || len(pes.Payload) != 0 {
			t.Fatalf("invalid PES accepted: %x", b)
		}
	}
}

func TestInvalidAACPacketDropped(t *testing.T) {
	p := &PES{StreamType: StreamTypeAAC, Payload: []byte{0xff, 0xf1, 0x50, 0x80, 0, 0x1f, 0xfc, 1}}
	if p.GetPacket() != nil || p.Payload != nil {
		t.Fatal("invalid AAC PES retained")
	}
}
