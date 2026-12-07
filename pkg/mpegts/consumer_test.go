package mpegts

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/pion/rtp"
)

func TestRawHEVCConsumer(t *testing.T) {
	ps := h264.JoinNALU([]byte{0x40, 1, 0x80}, []byte{0x42, 1, 0x80}, []byte{0x44, 1, 0x80})
	codec := h265.AVCCToCodec(ps)
	frame := h264.JoinNALU([]byte{0x26, 1, 0x80})
	c := NewConsumer()
	defer c.Stop()
	if err := c.AddTrack(c.Medias[0], codec, core.NewReceiver(nil, codec)); err != nil {
		t.Fatal(err)
	}
	c.Senders[0].Handler(&rtp.Packet{Payload: frame})
	got := c.wr.Writer.(*bytes.Buffer).Bytes()
	want := annexb.DecodeAVCC(h264.Join(ps, frame), false)
	// These small NAL units fit in a single TS packet.
	if !bytes.Contains(got, want) {
		t.Fatalf("missing parameter sets: %x", got)
	}
}
