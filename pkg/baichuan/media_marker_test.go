package baichuan

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func markerIFrame(codec string, payload []byte, declared uint32, timestamp uint32) []byte {
	return makeVideoFixture(videoFrameFixture{
		magic: mediaIFrameMin, codec: codec, payload: payload, declared: declared, timestamp: timestamp,
	})
}

func markerPreview(t *testing.T) *Preview {
	t.Helper()
	parser, err := NewMediaParser(Limits{})
	requireNoError(t, err)
	client := &Client{done: make(chan struct{}), previews: make(map[previewKey]*Preview)}
	return &Preview{client: client, messages: make(chan message, 16), queueLimit: int64(parser.limits.MaxMediaBuffer),
		done: make(chan struct{}), parser: parser}
}

func enqueueMarker(p *Preview, data []byte, encryptLen *int) {
	msg := message{binary: true, payload: data}
	if encryptLen != nil {
		msg.hasEncryptLen = true
		msg.encrypt = *encryptLen
	}
	p.deliver(msg)
}

func readMarkerPacket(t *testing.T, p *Preview) (MediaPacket, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return p.Read(ctx)
}

func positiveMarker() *int {
	n := 1
	return &n
}

func enqueueMarkerQualification(t *testing.T, p *Preview) {
	t.Helper()
	i := markerIFrame("H264", []byte{0, 0, 0, 1, 1, 2, 3, 4}, 8, 100)
	enqueueMarker(p, i[:mediaVideoHeaderSize], positiveMarker())
	enqueueMarker(p, i[mediaVideoHeaderSize:], nil)
	enqueueMarker(p, recoveryPFixture("H264"), positiveMarker())
}

func TestPreviewQualifiedMarkerRecoversShortIAtValidatedVideoStart(t *testing.T) {
	p := markerPreview(t)
	enqueueMarkerQualification(t, p)
	for _, want := range []MediaKind{MediaVideoI, MediaVideoP} {
		packet, err := readMarkerPacket(t, p)
		if err != nil || packet.Kind != want {
			t.Fatalf("qualification packet = %+v, %v; want %v", packet, err, want)
		}
	}

	payload := []byte{0, 0, 0, 1, 1, 2, 3, 4}
	short := markerIFrame("H264", payload, 4096, 200)
	enqueueMarker(p, short[:mediaVideoHeaderSize+4], positiveMarker())
	enqueueMarker(p, short[mediaVideoHeaderSize+4:], nil)
	enqueueMarker(p, recoveryPFixture("H264"), positiveMarker())
	first, err := readMarkerPacket(t, p)
	if err != nil || first.Kind != MediaVideoI || !first.ShortVideo || first.Timestamp != 200 || !bytes.Equal(first.Data, payload) {
		t.Fatalf("qualified short I = %+v, %v", first, err)
	}
	second, err := readMarkerPacket(t, p)
	if err != nil || second.Kind != MediaVideoP {
		t.Fatalf("marked successor = %+v, %v", second, err)
	}
	if got := p.Stats(); got.BoundaryAdjustments != 1 || got.ShortVideoUnits != 1 {
		t.Fatalf("short-I accounting = %+v, want one adjustment", got)
	}
}

func TestPreviewMarkerHintRequiresSessionQualification(t *testing.T) {
	for _, marked := range []bool{true, false} {
		t.Run(map[bool]string{true: "first truncation", false: "binary flag only"}[marked], func(t *testing.T) {
			p := markerPreview(t)
			short := markerIFrame("H264", []byte{0, 0, 0, 1, 1, 2, 3, 4}, 4096, 300)
			var marker *int
			if marked {
				marker = positiveMarker()
			}
			enqueueMarker(p, short, marker)
			enqueueMarker(p, recoveryPFixture("H264"), positiveMarker())
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()
			packet, err := p.Read(ctx)
			if err == nil || !errors.Is(err, context.DeadlineExceeded) || packet.Kind != 0 {
				t.Fatalf("unqualified marker produced packet %+v, err %v", packet, err)
			}
			if got := p.Stats(); got.BoundaryAdjustments != 0 || got.ShortVideoUnits != 0 {
				t.Fatalf("unexpected adjustment accounting: %+v", got)
			}
		})
	}
}

func TestMediaParserPublicAppendHasNoMarkerAuthority(t *testing.T) {
	p := newTestMediaParser(t, Limits{})
	short := markerIFrame("H264", []byte{0, 0, 0, 1, 1, 2, 3, 4}, 4096, 400)
	appendMedia(t, p, short)
	packets, err := p.Append(recoveryPFixture("H264"))
	if err != nil || len(packets) != 0 || p.Stats().ShortVideoUnits != 0 {
		t.Fatalf("raw Append acquired marker authority: packets=%+v stats=%+v err=%v", packets, p.Stats(), err)
	}
}
