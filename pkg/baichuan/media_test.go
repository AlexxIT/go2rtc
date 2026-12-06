package baichuan

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

const testVideoHeaderSize = 24

func testPadding(size uint32) int { return int((8 - size%8) % 8) }

type videoFrameFixture struct {
	magic, declared, extra, timestamp, wallTime uint32
	codec                                       string
	payload                                     []byte
	pad                                         int
}

func makeVideoFixture(frame videoFrameFixture) []byte {
	start := testVideoHeaderSize + int(frame.extra)
	wire := make([]byte, start+len(frame.payload)+frame.pad)
	binary.LittleEndian.PutUint32(wire, frame.magic)
	copy(wire[4:8], frame.codec)
	binary.LittleEndian.PutUint32(wire[8:12], frame.declared)
	binary.LittleEndian.PutUint32(wire[12:16], frame.extra)
	binary.LittleEndian.PutUint32(wire[16:20], frame.timestamp)
	if frame.extra >= 4 {
		binary.LittleEndian.PutUint32(wire[24:28], frame.wallTime)
	}
	copy(wire[start:], frame.payload)
	return wire
}

func makeAACFixture(payload []byte, size uint16) []byte {
	wire := make([]byte, 8+int(size)+testPadding(uint32(size)))
	binary.LittleEndian.PutUint32(wire, mediaAAC)
	binary.LittleEndian.PutUint16(wire[4:6], size)
	binary.LittleEndian.PutUint16(wire[6:8], size)
	copy(wire[8:], payload)
	return wire
}

func makeADPCMFixture(payload []byte, size uint16, marker uint32) []byte {
	wire := make([]byte, 8+int(size)+testPadding(uint32(size)))
	binary.LittleEndian.PutUint32(wire, mediaADPCM)
	binary.LittleEndian.PutUint16(wire[4:6], size)
	binary.LittleEndian.PutUint16(wire[6:8], size)
	binary.LittleEndian.PutUint32(wire[8:12], marker)
	copy(wire[12:], payload)
	return wire
}

func videoFixture() []byte {
	return makeVideoFixture(videoFrameFixture{
		magic: mediaIFrameMin, codec: "H265", payload: []byte{1, 2, 3}, declared: 3,
		extra: 8, timestamp: 123456, wallTime: 1000, pad: 5,
	})
}

func infoFixture() []byte {
	b := make([]byte, 32)
	binary.LittleEndian.PutUint32(b, mediaInfoV2)
	binary.LittleEndian.PutUint32(b[4:8], 32)
	binary.LittleEndian.PutUint32(b[8:12], 3840)
	binary.LittleEndian.PutUint32(b[12:16], 2160)
	b[17] = 20
	return b
}

func recoveryPFixture(codec string) []byte {
	nal := []byte{1}
	if codec == "H265" {
		nal = []byte{2, 1}
	}
	payload := append([]byte{0, 0, 0, 1}, nal...)
	return makeVideoFixture(videoFrameFixture{
		magic: mediaPFrameMin, codec: codec, payload: payload, declared: uint32(len(payload)),
		pad: testPadding(uint32(len(payload))),
	})
}

func recoveryADPCMFixture() []byte {
	return makeADPCMFixture([]byte{0, 0}, 6, 0x34120100)
}

func recoveryAACFixture() []byte {
	return makeAACFixture([]byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x00, 0x00, 0x55}, 8)
}

func TestMediaParserSplitAndOwnership(t *testing.T) {
	p := newTestMediaParser(t, Limits{})
	video, info := videoFixture(), infoFixture()
	appendMedia(t, p, video[:19])
	tail := append(video[19:], info[:8]...)
	packets := appendMedia(t, p, tail, MediaVideoI)
	packet := packets[0]
	if packet.Codec != "H265" || packet.Timestamp != 123456 || packet.WallTime.Unix() != 1000 ||
		!bytes.Equal(packet.Data, []byte{1, 2, 3}) {
		t.Fatalf("unexpected packet: %+v", packet)
	}
	clear(tail)
	if packet.Data[0] != 1 || cap(packet.Data) != len(packet.Data) {
		t.Fatal("packet data aliases input or exposes buffered residue")
	}
	_ = append(packet.Data, 0xff)
	packets = appendMedia(t, p, info[8:], MediaInfo)
	if packets[0].Width != 3840 {
		t.Fatalf("appending to packet corrupted residue: %+v", packets[0])
	}
}

func TestMediaParserRecoversUnknownPrefix(t *testing.T) {
	for length := 1; length <= 4; length++ {
		p := newTestMediaParser(t, Limits{})
		appendMedia(t, p, append([]byte{9, 8, 7, 6}[:length], infoFixture()...), MediaDiscontinuity, MediaInfo)
	}
}

func TestMediaParserUnpaddedFragmentDoesNotConsumeNextHeader(t *testing.T) {
	audio := makeAACFixture([]byte("audio"), 5)[:13]
	info := infoFixture()
	p := newTestMediaParser(t, Limits{})
	appendMedia(t, p, append(audio, info[:3]...))
	packets := appendMedia(t, p, info[3:], MediaAAC, MediaInfo)
	if string(packets[0].Data) != "audio" {
		t.Fatalf("unexpected audio packet: %q", packets[0].Data)
	}
}

func TestMediaParserFrameLimit(t *testing.T) {
	p := newTestMediaParser(t, Limits{MaxMediaFrame: 64, MaxMediaBuffer: 160, MaxResync: 64})
	var err error
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b, mediaPFrameMin)
	copy(b[4:8], "H264")
	binary.LittleEndian.PutUint32(b[8:12], 100)
	appendMedia(t, p, b)
	if _, err = p.Append(make([]byte, 64+mediaRecoveryLookahead)); err == nil || !strings.Contains(err.Error(), "video frame 128 exceeds limit 64") {
		t.Fatalf("unexpected error: %v", err)
	}

	p, _ = NewMediaParser(Limits{MaxMediaFrame: 64, MaxMediaBuffer: 160, MaxResync: 64})
	binary.LittleEndian.PutUint32(b, mediaIFrameMin)
	binary.LittleEndian.PutUint32(b[8:12], 0)
	binary.LittleEndian.PutUint32(b[12:16], ^uint32(0))
	appendMedia(t, p, b)
	if _, err = p.Append(make([]byte, 64+mediaRecoveryLookahead)); err == nil || !strings.Contains(err.Error(), "video frame 4294967319 exceeds limit 64") {
		t.Fatalf("unexpected I-frame error: %v", err)
	}

	p, _ = NewMediaParser(Limits{MaxMediaFrame: 64, MaxMediaBuffer: 160, MaxResync: 64})
	b = make([]byte, 72)
	binary.LittleEndian.PutUint32(b, mediaIFrameMin)
	copy(b[4:8], "H264")
	binary.LittleEndian.PutUint32(b[8:12], 40)
	if _, err = p.Append(append(b, infoFixture()...)); !errors.Is(err, errNoKeyframeBoundary) {
		t.Fatalf("accepted adjusted I-frame beyond limit: %v", err)
	}
}

func TestMediaParserAppendLimit(t *testing.T) {
	p := newTestMediaParser(t, Limits{MaxMediaFrame: 64, MaxMediaBuffer: 160, MaxResync: 64})
	var err error
	if _, err = p.Append(make([]byte, 161)); err == nil || !strings.Contains(err.Error(), "media buffer exceeds limit 160") {
		t.Fatalf("unexpected append error: %v", err)
	}
	if p.buf != nil {
		t.Fatal("oversized append changed parser state")
	}
}

func TestMediaParserPacketLimit(t *testing.T) {
	frame := recoveryAACFixture()
	wire := bytes.Repeat(frame, maxMediaPackets+1)
	p := newTestMediaParser(t, Limits{})
	packets, err := p.Append(wire)
	if err == nil || !strings.Contains(err.Error(), "media packet count exceeds limit 4096") ||
		len(packets) != maxMediaPackets || len(p.buf) != len(frame) {
		t.Fatalf("packet limit: packets=%d remaining=%d err=%v", len(packets), len(p.buf), err)
	}
	appendMedia(t, p, nil, MediaAAC)

	preview := &Preview{
		client:   &Client{previews: make(map[previewKey]*Preview)},
		messages: make(chan message, 1), queueLimit: int64(len(wire)),
		done: make(chan struct{}), parser: newTestMediaParser(t, Limits{}),
	}
	preview.deliver(message{payload: wire})
	packet, err := preview.Read(context.Background())
	if err == nil || !strings.Contains(err.Error(), "media packet count exceeds limit 4096") ||
		packet.Kind != 0 || len(preview.packets) != 0 {
		t.Fatalf("oversized batch escaped: kind=%d packets=%d err=%v", packet.Kind, len(preview.packets), err)
	}
}

func brokenPWithAAC() []byte {
	b := makeVideoFixture(videoFrameFixture{
		magic: mediaPFrameMin, codec: "H264", payload: make([]byte, 24), declared: 81,
	})
	audio := makeAACFixture([]byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0xa0, 0}, 13)
	b = append(b, audio...)
	b = append(b, infoFixture()...)
	return append(b, infoFixture()...)
}

func newTestMediaParser(t *testing.T, limits Limits) *MediaParser {
	t.Helper()
	p, err := NewMediaParser(limits)
	requireNoError(t, err)
	return p
}

func appendMedia(t *testing.T, p *MediaParser, data []byte, kinds ...MediaKind) []MediaPacket {
	t.Helper()
	packets, err := p.Append(data)
	if err != nil || len(packets) != len(kinds) {
		t.Fatalf("append %d bytes: packets=%+v err=%v, want kinds %v", len(data), packets, err, kinds)
	}
	for i, kind := range kinds {
		if packets[i].Kind != kind {
			t.Fatalf("packet %d: kind %v, want %v", i, packets[i].Kind, kind)
		}
	}
	return packets
}

func FuzzMediaParser(f *testing.F) {
	f.Add(videoFixture())
	f.Add(infoFixture())
	f.Add(brokenPWithAAC())
	f.Add(append(append([]byte(nil), recoveryAACFixture()...), infoFixture()...))
	f.Add(append(append([]byte(nil), recoveryADPCMFixture()...), infoFixture()...))
	f.Add(append(append(append([]byte(nil), recoveryAACFixture()...), recoveryADPCMFixture()...), infoFixture()...))
	f.Fuzz(func(t *testing.T, data []byte) {
		var original []byte
		if len(data) <= defaultMaxMediaFrame {
			original = append([]byte(nil), data...)
		}
		p := newTestMediaParser(t, Limits{MaxMediaFrame: 4096, MaxMediaBuffer: 8192, MaxResync: 1024})
		_, _ = p.Append(data)
		yielded := 0
		_ = RecoverAudio(data, func(MediaPacket) error { yielded++; return nil })
		if yielded > maxMediaPackets {
			t.Fatalf("recovered audio count %d exceeds limit %d", yielded, maxMediaPackets)
		}
		if original != nil && !bytes.Equal(data, original) {
			t.Fatal("recover audio mutated input")
		}
	})
}
