package aac

import (
	"bytes"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// ADTS timestamps must use the clock rate of the codec, because RTPPay and the
// timeline of the receiver compare them with this clock.
func TestProducerTimestamps(t *testing.T) {
	for _, rate := range []uint32{8000, 16000, 44100, 48000} {
		codec := ConfigToCodec(EncodeConfig(TypeAACLC, rate, 1, false))
		frame := append(CodecToADTS(codec), 1, 2, 3, 4)
		WriteADTSSize(frame, uint16(len(frame)))

		prod, err := Open(bytes.NewReader(bytes.Repeat(frame, 20)))
		if err != nil {
			t.Fatal(err)
		}

		media := prod.Medias[0]
		track, err := prod.GetTrack(media, media.Codecs[0])
		if err != nil {
			t.Fatal(err)
		}

		var source, sent []uint32
		pay := RTPPay(track.Codec, func(packet *core.Packet) {
			sent = append(sent, packet.Timestamp)
		})
		track.AppendChild(&core.Node{Input: func(packet *core.Packet) {
			source = append(source, packet.Timestamp)
			pay(packet)
		}})

		if err = prod.Start(); err != io.EOF {
			t.Fatal(err)
		}
		if len(sent) != 20 {
			t.Fatalf("%d Hz: %d packets, want 20", rate, len(sent))
		}
		for i := range sent {
			want := uint32(i) * AUTime
			if source[i]-source[0] != want || sent[i] != want {
				t.Fatalf("%d Hz, packet %d: source %d, sent %d, want %d", rate, i, source[i]-source[0], sent[i], want)
			}
		}
	}
}
