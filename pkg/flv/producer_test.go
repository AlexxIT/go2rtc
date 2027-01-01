package flv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
)

func TestTimeToRTP(t *testing.T) {
	// Reolink camera has 20 FPS
	// Video timestamp increases by 50ms, SampleRate 90000, RTP timestamp increases by 4500
	// Audio timestamp increases by 64ms, SampleRate 16000, RTP timestamp increases by 1024
	frameN := 1
	for i := 0; i < 32; i++ {
		// 1000ms/(90000/4500) = 50ms
		if want, got := uint32(frameN*4500), TimeToRTP(uint32(frameN*50), 90000); got != want {
			t.Fatalf("TimeToRTP(uint32(frameN*50), 90000) = %v, want %v", got, want)
		}
		// 1000ms/(16000/1024) = 64ms
		if want, got := uint32(frameN*1024), TimeToRTP(uint32(frameN*64), 16000); got != want {
			t.Fatalf("TimeToRTP(uint32(frameN*64), 16000) = %v, want %v", got, want)
		}
		frameN *= 2
	}
}

// Some RTMP servers send a tag with zero data size before the codec headers.
// probe and Start read the payload, so readPacket must skip it.
func TestReadPacketSkipsEmptyTag(t *testing.T) {
	for _, tagType := range []byte{TagAudio, TagVideo, TagData} {
		var b []byte
		b = append(b, 0, 0, 0, 0)                            // previous tag size
		b = append(b, tagType, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0) // empty tag
		b = append(b, 0, 0, 0, 11)                           // previous tag size
		b = append(b, TagVideo, 0, 0, 2, 0x01, 0x02, 0x03, 0x04, 0, 0, 0)
		b = append(b, 0x17, 0x00)

		c := &Producer{rd: bytes.NewReader(b)}
		pkt, err := c.readPacket()
		if err != nil {
			t.Fatal(err)
		}
		if got := pkt.PayloadType; got != uint8(TagVideo) {
			t.Fatalf("pkt.PayloadType = %v, want %v", got, uint8(TagVideo))
		}
		if got := pkt.Timestamp; got != uint32(0x04010203) {
			t.Fatalf("pkt.Timestamp = %v, want %v", got, uint32(0x04010203))
		}
		if want, got := []byte{0x17, 0x00}, pkt.Payload; !bytes.Equal(got, want) {
			t.Fatalf("pkt.Payload = %x, want %x", got, want)
		}
	}
}

func TestStartSkipsEmptyVideoFrames(t *testing.T) {
	header := []byte{0x17, PacketTypeAVCNALU, 0, 0, 0}
	idr := h264.JoinNALU([]byte{0x65, 0x88})
	var stream []byte
	for _, payload := range [][]byte{
		header[:2],
		header,
		append(bytes.Clone(header), 0, 0, 0),
		append(append(bytes.Clone(header), 0, 0, 0, 0), idr...),
	} {
		stream = append(stream, 0, 0, 0, 0) // previous tag size
		stream = append(stream, TagVideo, 0, 0, byte(len(payload)), 0, 0, 10, 0, 0, 0, 0)
		stream = append(stream, payload...)
	}

	track := core.NewReceiver(&core.Media{Kind: core.KindVideo}, &core.Codec{Name: core.CodecH264, ClockRate: 90000})
	var packets []*core.Packet
	track.Input = func(packet *core.Packet) {
		packets = append(packets, packet)
	}
	prod := &Producer{rd: bytes.NewReader(stream), video: track}

	if err, want := prod.Start(), io.EOF; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if got := len(packets); got != 1 {
		t.Fatalf("len(packets) = %v, want %v", got, 1)
	}
	if want, got := idr, packets[0].Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("packets[0].Payload = %x, want %x", got, want)
	}
	if got := packets[0].Timestamp; got != uint32(900) {
		t.Fatalf("packets[0].Timestamp = %v, want %v", got, uint32(900))
	}
}

func TestProbeReplay(t *testing.T) {
	stream := []byte{'F', 'L', 'V', 1, 4, 0, 0, 0, 9}
	add := func(tag byte, ts byte, payload []byte) {
		stream = append(stream, 0, 0, 0, 0) // previous tag size
		stream = append(stream, tag, 0, 0, byte(len(payload)), 0, 0, ts, 0, 0, 0, 0)
		stream = append(stream, payload...)
	}
	add(TagAudio, 0, []byte{0xAF, 0, 0x12, 0x10}) // AAC config
	add(TagAudio, 10, []byte{0xAF, 1, 0x11})      // consumed during probe
	add(TagData, 0, []byte("onMetaData audiocodecid"))
	add(TagAudio, 20, []byte{0xAF, 1, 0x22}) // read after probe

	rd := bytes.NewReader(stream)
	prod, err := Open(rd)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(prod.Medias); got != 1 {
		t.Fatalf("len(prod.Medias) = %v, want %v", got, 1)
	}
	if got := prod.Medias[0].Codecs[0].Name; got != core.CodecAAC {
		t.Fatalf("prod.Medias[0].Codecs[0].Name = %q, want %q", got, core.CodecAAC)
	}
	if got := rd.Len(); got <= 0 {
		t.Fatalf("rd.Len() = %v, want > %v", got, 0)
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
	if want, got := []byte{0x11}, packets[0].Payload; !bytes.Equal(got, want) {
		t.Fatalf("packets[0].Payload = %x, want %x", got, want)
	}
	if want, got := []byte{0x22}, packets[1].Payload; !bytes.Equal(got, want) {
		t.Fatalf("packets[1].Payload = %x, want %x", got, want)
	}
	if got := packets[0].Timestamp; got != uint32(441) {
		t.Fatalf("packets[0].Timestamp = %v, want %v", got, uint32(441))
	}
	if got := packets[1].Timestamp; got != uint32(882) {
		t.Fatalf("packets[1].Timestamp = %v, want %v", got, uint32(882))
	}
}

func TestProbeEmptyTagsLimit(t *testing.T) {
	stream := []byte{'F', 'L', 'V', 1, 4, 0, 0, 0, 9}
	// Empty tags are skipped inside readPacket and never enter Probe.
	stream = append(stream, make([]byte, core.ProbeSize+30)...)
	rd := bytes.NewReader(stream)
	if _, err := Open(rd); err == nil {
		t.Fatal("expected probe to fail")
	}
	if rd.Len() != 30 {
		t.Fatalf("unread bytes = %d, want 30", rd.Len())
	}
}

func TestShortTags(t *testing.T) {
	tag := func(tagType byte, payload ...byte) []byte {
		b := []byte{0, 0, 0, 0, tagType, 0, 0, byte(len(payload)), 0, 0, 0, 0, 0, 0, 0}
		return append(b, payload...)
	}

	b := []byte("FLV\x01\x05\x00\x00\x00\x09")
	b = append(b, tag(TagAudio, 0xAF)...)
	b = append(b, tag(TagVideo, 0x17)...)
	b = append(b, tag(TagVideo, 0x90, 'h', 'v')...)

	c := &Producer{rd: bytes.NewReader(b)}
	if err := c.probe(); !errors.Is(err, io.EOF) {
		t.Fatalf("probe err = %v, want %v", err, io.EOF)
	}

	c = &Producer{rd: bytes.NewReader(append(tag(TagAudio, 0xAF), tag(TagAudio, 0xAF, 1)...))}
	c.audio = core.NewReceiver(nil, &core.Codec{Name: core.CodecAAC, ClockRate: 48000})
	if err := c.Start(); !errors.Is(err, io.EOF) {
		t.Fatalf("start err = %v, want %v", err, io.EOF)
	}
}

func TestReadHeaderSize(t *testing.T) {
	const bodySize = 2 * maxHeaderSize

	for size, ok := range map[uint32]bool{8: false, 9: true, 12: true, maxHeaderSize + 1: false} {
		b := binary.BigEndian.AppendUint32([]byte("FLV\x01\x05"), size)
		rd := bytes.NewReader(append(b, make([]byte, bodySize)...))

		c := &Producer{rd: rd}
		if err := c.readHeader(); (err == nil) != ok {
			t.Fatalf("size %d: err = %v", size, err)
		}
		// The extra header bytes must be skipped.
		if want := bodySize - int(size-9); ok && rd.Len() != want {
			t.Fatalf("size %d: unread bytes = %d, want %d", size, rd.Len(), want)
		}
	}
}
