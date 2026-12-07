package mpegts

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProbeReplay(t *testing.T) {
	muxer := NewMuxer()
	pid := muxer.AddTrack(StreamTypePCMATapo, 8000)
	stream := append([]byte(nil), muxer.GetHeader()...)
	stream = append(stream, muxer.GetPayload(pid, 0, []byte{1, 2})...)
	stream = append(stream, muxer.GetPayload(pid, 160, []byte{3, 4})...)

	rd := bytes.NewReader(stream)
	prod, err := Open(rd)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(prod.Medias); got != 1 {
		t.Fatalf("len(prod.Medias) = %v, want %v", got, 1)
	}
	if got := rd.Len(); got != PacketSize {
		t.Fatalf("rd.Len() = %v, want %v", got, PacketSize)
	}
	track, err := prod.GetTrack(prod.Medias[0], prod.Medias[0].Codecs[0])
	if err != nil {
		t.Fatal(err)
	}
	var packets []*core.Packet
	track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }

	if err, want := prod.Start(), io.EOF; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if got := len(packets); got != 2 {
		t.Fatalf("len(packets) = %v, want %v", got, 2)
	}
	if want, got := []byte{1, 2}, packets[0].Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("packets[0].Payload = %x, want %x", got, want)
	}
	if want, got := []byte{3, 4}, packets[1].Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("packets[1].Payload = %x, want %x", got, want)
	}
	if got := packets[0].Timestamp; got != uint32(0) {
		t.Fatalf("packets[0].Timestamp = %v, want %v", got, uint32(0))
	}
	if got := packets[1].Timestamp; got != uint32(160) {
		t.Fatalf("packets[1].Timestamp = %v, want %v", got, uint32(160))
	}
	if want, got := packets[0].SequenceNumber+1, packets[1].SequenceNumber; got != want {
		t.Fatalf("packets[1].SequenceNumber = %v, want %v", got, want)
	}
}
