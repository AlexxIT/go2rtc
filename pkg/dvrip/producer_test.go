package dvrip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProbeReplay(t *testing.T) {
	chunk := func(payload []byte) []byte {
		b := make([]byte, 20)
		b[0] = 255
		binary.LittleEndian.PutUint32(b[16:], uint32(len(payload)))
		return append(b, payload...)
	}
	audio := func(value byte) []byte {
		b := []byte{0, 0, 1, 0xFA, 14, 2, 8, 0}
		return append(b, bytes.Repeat([]byte{value}, 8)...)
	}
	video := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0xac, 0x24, 0, 0, 0, 1, 0x68, 0xee, 0x32, 0xc8, 0xb0}
	frame := make([]byte, 16)
	copy(frame, []byte{0, 0, 1, 0xFC, 2, 25})
	binary.LittleEndian.PutUint32(frame[12:], uint32(len(video)))
	frame = append(frame, video...)

	// The third packet is already in client.buf when probing finishes.
	payload := append(audio(1), frame...)
	payload = append(payload, audio(2)...)
	stream := append(chunk([]byte(`{"Ret":100}`)), chunk(payload)...)
	stream = append(stream, chunk(audio(3))...)

	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	go func() { _, _ = io.Copy(io.Discard, peer) }()

	prod := &Producer{client: &Client{conn: conn, rd: bytes.NewReader(stream)}}
	if err := prod.probe(); err != nil {
		t.Fatal(err)
	}
	if prod.video == nil || prod.audio == nil {
		t.Fatal("probe did not discover both tracks")
	}
	if len(prod.client.buf) != 16 {
		t.Fatalf("buffered bytes = %d, want 16", len(prod.client.buf))
	}
	var packets []*core.Packet
	prod.audio.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }
	prod.video.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }
	if err := prod.Start(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if len(packets) != 4 {
		t.Fatalf("packets = %d, want 4", len(packets))
	}
	for i, j := range []int{0, 2, 3} {
		if !bytes.Equal(packets[j].Payload, bytes.Repeat([]byte{byte(i + 1)}, 8)) {
			t.Fatalf("audio packet %d lost or reordered", i)
		}
	}
	if len(packets[1].Payload) == 0 {
		t.Fatal("missing video packet")
	}
}

// probeStream is a camera answer to Play followed by the given media packets.
func probeStream(packets ...[]byte) []byte {
	chunk := func(payload []byte) []byte {
		b := make([]byte, 20)
		b[0] = 255
		binary.LittleEndian.PutUint32(b[16:], uint32(len(payload)))
		return append(b, payload...)
	}
	stream := chunk([]byte(`{"Ret":100}`))
	for _, packet := range packets {
		stream = append(stream, chunk(packet)...)
	}
	return stream
}

func probeVideo() []byte {
	video := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0xac, 0x24, 0, 0, 0, 1, 0x68, 0xee, 0x32, 0xc8, 0xb0}
	frame := make([]byte, 16)
	copy(frame, []byte{0, 0, 1, 0xFC, 2, 25})
	binary.LittleEndian.PutUint32(frame[12:], uint32(len(video)))
	return append(frame, video...)
}

func probeAudio() []byte {
	return append([]byte{0, 0, 1, 0xFA, 14, 2, 8, 0}, bytes.Repeat([]byte{1}, 8)...)
}

func probeWith(t *testing.T, media string, stream []byte) (*Producer, error) {
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	go func() { _, _ = io.Copy(io.Discard, peer) }()

	prod := &Producer{client: &Client{conn: conn, rd: bytes.NewReader(stream), media: media}}
	return prod, prod.probe()
}

// A lens without a microphone sends video only. With #media=video the probe
// ends at the first video frame instead of waiting for sound.
func TestProbeMediaVideo(t *testing.T) {
	// Without #media, the probe waits for sound and reads past the frame
	if _, err := probeWith(t, "", probeStream(probeVideo())); !errors.Is(err, io.EOF) {
		t.Fatalf("probe without media: err = %v, want EOF", err)
	}

	prod, err := probeWith(t, "video", probeStream(probeVideo()))
	if err != nil {
		t.Fatal(err)
	}
	if prod.video == nil || prod.audio != nil {
		t.Fatal("want the video track only")
	}
}

func TestProbeMediaAudio(t *testing.T) {
	prod, err := probeWith(t, "audio", probeStream(probeVideo(), probeAudio()))
	if err != nil {
		t.Fatal(err)
	}
	if prod.video != nil || prod.audio == nil {
		t.Fatal("want the audio track only")
	}
}

func TestDialMedia(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close() // the login fails; Dial has read the URL by then
		}
	}()

	client := &Client{}
	_ = client.Dial("dvrip://" + ln.Addr().String() + "?channel=2#media=video#timeout=5")
	if client.media != "video" {
		t.Fatalf("media = %q, want video", client.media)
	}
}
