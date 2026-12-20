package mpegts

import (
	"bytes"
	"testing"
)

func TestCutOPUSPacket(t *testing.T) {
	// Tapo D235: raw packet (TOC 0x58: SILK WB 60 ms, mono) without control header
	raw := []byte{0x58, 0x01, 0xb8, 0xdc, 0x89, 0xfe, 0x6f, 0x18}
	packet, left := CutOPUSPacket(raw)
	if !bytes.Equal(packet, raw) || left != nil {
		t.Fatalf("raw: packet=%x left=%x", packet, left)
	}

	// FFmpeg: control header (prefix 0x3FF, no flags, size 3) before each packet
	ffmpeg := []byte{0x7F, 0xE0, 3, 0xF8, 0xFF, 0xFE, 0x7F, 0xE0, 1, 0xF8}
	packet, left = CutOPUSPacket(ffmpeg)
	if !bytes.Equal(packet, []byte{0xF8, 0xFF, 0xFE}) {
		t.Fatalf("ffmpeg: packet=%x", packet)
	}
	packet, left = CutOPUSPacket(left)
	if !bytes.Equal(packet, []byte{0xF8}) || len(left) != 0 {
		t.Fatalf("ffmpeg: packet=%x left=%x", packet, left)
	}

	if packet, left = CutOPUSPacket(nil); packet != nil || left != nil {
		t.Fatal("empty")
	}
}
