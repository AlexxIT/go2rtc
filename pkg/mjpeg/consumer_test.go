package mjpeg

import (
	"bytes"
	"image/jpeg"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestConsumerHuffmanTables(t *testing.T) {
	encoded, withoutDHT := testFrames(t)

	// An APP1 header other than Exif, which FixJPEG would re-encode.
	unknownHeader := append([]byte{0xFF, markerSOI, 0xFF, 0xE1, 0, 8, 'O', 'T', 'H', 'E', 'R', 0}, encoded[2:]...)

	tests := []struct {
		name        string
		frame, want []byte
	}{
		{"adds missing tables", withoutDHT, InjectDHT(withoutDHT)},
		{"keeps existing tables", encoded, encoded},
		{"keeps unknown header", unknownHeader, unknownHeader},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			codec := &core.Codec{Name: core.CodecJPEG, PayloadType: core.PayloadTypeRAW}
			c := NewConsumer()
			defer c.Stop()
			if err := c.AddTrack(c.Medias[0], codec, core.NewReceiver(nil, codec)); err != nil {
				t.Fatal(err)
			}
			c.Senders[0].Handler(&rtp.Packet{Payload: tt.frame})

			got := c.wr.Writer.(*bytes.Buffer).Bytes()
			if !bytes.Equal(got, tt.want) {
				t.Fatal("unexpected frame")
			}
			if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
