package wav

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// Packets hold up to 20 ms or 320 bytes of whole frames, the short last
// packet is kept, and timestamps count sample frames, not bytes.
func TestProducerPackets(t *testing.T) {
	for _, tc := range []struct {
		codec      core.Codec
		size       int
		sizes      []int
		timestamps []uint32
		err        error
	}{
		{core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, 440, []int{160, 160, 120}, []uint32{0, 160, 320}, io.EOF},
		{core.Codec{Name: core.CodecPCML, ClockRate: 8000}, 640, []int{320, 320}, []uint32{0, 160}, io.EOF},
		{core.Codec{Name: core.CodecPCML, ClockRate: 48000, Channels: 2}, 324, []int{320, 4}, []uint32{0, 80}, io.EOF},
		{core.Codec{Name: core.CodecPCMU, ClockRate: 16000}, 73, []int{73}, []uint32{0}, io.EOF},
		// half a 16-bit sample at the end can't be played
		{core.Codec{Name: core.CodecPCML, ClockRate: 16000}, 321, []int{320}, []uint32{0}, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.codec.String(), func(t *testing.T) {
			data := make([]byte, tc.size)
			for i := range data {
				data[i] = byte(i)
			}

			p, err := Open(bytes.NewReader(append(Header(&tc.codec), data...)))
			if err != nil {
				t.Fatal(err)
			}

			media := p.GetMedias()[0]
			r, err := p.GetTrack(media, media.Codecs[0])
			if err != nil {
				t.Fatal(err)
			}

			var sizes []int
			var timestamps []uint32
			var payload []byte
			r.Input = func(pkt *core.Packet) {
				if pkt.SequenceNumber != uint16(len(sizes)) {
					t.Errorf("sequence: %d", pkt.SequenceNumber)
				}
				sizes = append(sizes, len(pkt.Payload))
				timestamps = append(timestamps, pkt.Timestamp)
				payload = append(payload, pkt.Payload...)
			}

			if err = p.Start(); err != tc.err {
				t.Errorf("Start: %v, want %v", err, tc.err)
			}
			if !slices.Equal(sizes, tc.sizes) || !slices.Equal(timestamps, tc.timestamps) {
				t.Fatalf("sizes %v, timestamps %v; want %v, %v", sizes, timestamps, tc.sizes, tc.timestamps)
			}
			if n := len(payload); !bytes.Equal(payload, data[:n]) || p.Recv < n {
				t.Fatalf("payload: got %d bytes, recv %d", n, p.Recv)
			}
		})
	}
}
