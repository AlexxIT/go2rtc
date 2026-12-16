package pipe

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProducerSyncTimestamps(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCML, ClockRate: 11025}
	dst := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	// 20 ms at 11025 Hz is not an integer number of input frames.
	const frames = 3*220 + 7
	p := OpenSync(src, bytes.NewReader(make([]byte, frames*2)))
	receiver := core.NewReceiver(p.Medias[0], dst)
	p.Receivers = []*core.Receiver{receiver}

	var ts uint32
	var seq uint16
	receiver.Input = func(pkt *core.Packet) {
		if pkt.Timestamp != ts || pkt.SequenceNumber != seq || len(pkt.Payload) == 0 {
			t.Fatalf("timestamp=%d sequence=%d bytes=%d", pkt.Timestamp, pkt.SequenceNumber, len(pkt.Payload))
		}
		ts += uint32(len(pkt.Payload) / 2)
		seq++
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if want := uint32(frames * 16000 / 11025); ts != want || seq != 4 {
		t.Fatalf("timestamp=%d packets=%d, want %d samples in 4 packets", ts, seq, want)
	}
}
