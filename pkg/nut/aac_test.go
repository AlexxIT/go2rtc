package nut

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestAACADTS(t *testing.T) {
	codec := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW}
	payload := []byte{1, 2, 3}
	adts := []byte{0xff, 0xf1, 0x60, 0x40, 0, 0x1f, 0xfc}
	adts = append(adts, payload...)
	aac.WriteADTSSize(adts, uint16(len(adts)))
	crc := []byte{0xff, 0xf0, 0x60, 0x40, 0, 0x1f, 0xfc, 0, 0}
	crc = append(crc, payload...)
	aac.WriteADTSSize(crc, uint16(len(crc)))

	for _, tc := range []struct {
		name string
		data []byte
		want []byte
	}{
		{"raw", payload, payload},
		{"ADTS", adts, payload},
		{"ADTS with CRC", crc, payload},
		{"size mismatch", adts[:len(adts)-1], adts[:len(adts)-1]},
		{"short CRC header", []byte{0xff, 0xf0, 0x60, 0x40, 1, 0x1f, 0xfc, 0}, []byte{0xff, 0xf0, 0x60, 0x40, 1, 0x1f, 0xfc, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := track{codec: codec}
			r := core.NewReceiver(nil, codec)
			var got *core.Packet
			r.Input = func(pkt *core.Packet) { got = pkt }
			if err := tr.writeFrame(r, tc.data, 1024); err != nil {
				t.Fatal(err)
			}
			if got == nil || got.Version != 0 || got.Timestamp != 1024 || !bytes.Equal(got.Payload, tc.want) {
				t.Fatalf("invalid AAC packet: %v", got)
			}
		})
	}
}
