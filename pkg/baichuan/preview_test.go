package baichuan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestPreviewQueueBudgets(t *testing.T) {
	for _, test := range []struct {
		name          string
		capacity      int
		bytesPerFrame int
	}{
		{name: "bytes", capacity: previewQueueMessages, bytesPerFrame: 20},
		{name: "messages", capacity: 1, bytesPerFrame: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &Client{previews: make(map[previewKey]*Preview)}
			preview := &Preview{
				client: client, messages: make(chan message, test.capacity),
				queueLimit: 32, done: make(chan struct{}),
			}
			frame := message{payload: make([]byte, test.bytesPerFrame)}
			preview.deliver(frame)
			preview.deliver(frame)
			if _, err := preview.Read(t.Context()); !errors.Is(err, ErrPreviewOverflow) {
				t.Fatalf("read after overflow: %v", err)
			}
			if err := preview.Err(); !errors.Is(err, ErrPreviewOverflow) ||
				len(preview.messages) != 1 || preview.queueBytes.Load() != int64(test.bytesPerFrame) {
				t.Fatalf("overflow: err=%v messages=%d bytes=%d", err, len(preview.messages), preview.queueBytes.Load())
			}
		})
	}
}

func TestPreviewReadPreservesPrefix(t *testing.T) {
	for _, terminal := range []error{io.EOF, errMediaFraming} {
		p := bufferPreview(t)
		prefix := append(recoveryPFixture("H264"), infoFixture()...)
		if terminal == io.EOF {
			p.deliver(message{payload: prefix})
			p.deliver(message{payload: infoFixture()})
			done := make(chan struct{})
			p.client.done, p.client.err = done, io.EOF
			close(done)
		} else {
			p.deliver(message{payload: append(prefix, bytes.Repeat([]byte{0xee}, mediaRecoveryWindow+128)...)})
			p.deliver(message{payload: infoFixture()}) // Beyond the malformed tail.
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := p.Read(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled read: %v", err)
		}
		want := []MediaKind{MediaVideoP, MediaInfo}
		if terminal == io.EOF {
			want = append(want, MediaInfo)
		}
		for _, kind := range want {
			if packet, err := p.Read(t.Context()); err != nil || packet.Kind != kind {
				t.Fatalf("before %v: got %d, %v, want %d", terminal, packet.Kind, err, kind)
			}
		}
		if _, err := p.Read(t.Context()); !errors.Is(err, terminal) {
			t.Fatalf("terminal: got %v, want %v", err, terminal)
		}
	}
}

func TestPreviewHistoryRequest(t *testing.T) {
	live, err := buildPreview(0, StreamMain, 0, 0)
	if err != nil || bytes.Contains(live, []byte("preRec")) {
		t.Fatalf("live request changed: %s (%v)", live, err)
	}
	history, err := buildPreview(0, StreamMain, 0, 25)
	if err != nil || !bytes.Contains(history, []byte("<preRec>25</preRec>")) {
		t.Fatalf("history request missing preRec: %s (%v)", history, err)
	}
	if _, err = (*Client)(nil).StartPreviewHistory(context.Background(), 0, StreamMain, 26); err == nil {
		t.Fatal("out-of-range history request admitted")
	}
}

func TestClientPreviewStartsWithFragmentedMedia(t *testing.T) {
	testClientPreviewStartsWithFragmentedMedia(t, previewRoute{channel: 1, stream: StreamSub}, true, false)
}

func TestClientPreviewStartsWithUnmarkedPlaintextMedia(t *testing.T) {
	testClientPreviewStartsWithFragmentedMedia(t, previewRoute{stream: StreamMain}, false, true)
}

func testClientPreviewStartsWithFragmentedMedia(t *testing.T, route previewRoute, lateACK, unmarked bool) {
	cam := newTestCamera(t, "admin", "password", nil)
	client, camera, cfg := cam.client, cam.peer, cam.cfg
	client.logged = unmarked
	// One protocol-valid I body, split into a prefix, remainder and full chunk.
	// Codec decoding is outside this client/parser routing regression.
	payload := bytes.Repeat([]byte{0x55}, 1024+13714+39850-28)
	copy(payload, []byte{0, 0, 0, 1, 0x26, 1, 0x80})
	video := makeVideoFixture(videoFrameFixture{
		magic: mediaIFrameMin, codec: "H265", payload: payload, declared: uint32(len(payload)),
		extra: 4, timestamp: 123456, wallTime: 1000, pad: testPadding(uint32(len(payload))),
	})
	cameraErr := cam.serve(t, !unmarked, func(state cipherState) error {
		return serveFragmentedPreview(camera, cfg, state, video, lateACK, unmarked)
	})
	t.Cleanup(func() {
		_ = client.Close()
		_ = camera.Close()
		if err := <-cameraErr; err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	preview, err := client.StartPreview(ctx, route.channel, route.stream)
	requireNoError(t, err)
	for _, kind := range []MediaKind{MediaInfo, MediaVideoI, MediaInfo} {
		packet, err := preview.Read(ctx)
		if err != nil || packet.Kind != kind {
			t.Fatalf("packet kind=%d, want %d: %v", packet.Kind, kind, err)
		}
		if kind == MediaVideoI && (packet.ShortVideo || packet.Timestamp != 123456 || !bytes.Equal(packet.Data, video[28:])) {
			t.Fatalf("startup I changed: short=%t bytes=%d, want %d", packet.ShortVideo, len(packet.Data), len(video)-28)
		}
	}
}

func serveFragmentedPreview(conn net.Conn, cfg Config, state cipherState, video []byte, lateACK, unmarked bool) error {
	msg, err := readTestMessage(conn, cfg.Limits, state, false)
	if err != nil {
		return err
	}
	if msg.header.Command != commandPreview {
		return fmt.Errorf("expected preview request, got %d", msg.header.Command)
	}
	h := msg.header
	h.ResponseCode = 200
	for i, part := range []struct {
		data    []byte
		flagged bool
	}{
		{infoFixture(), true}, {video[:1024], true},
		{video[1024:14738], false}, {video[14738:], false}, {infoFixture(), true},
	} {
		ext := []byte("<Extension><checkPos>0</checkPos></Extension>")
		data := part.data
		if unmarked && i == 0 {
			if err := writeTestFrame(conn, h, nil, data[:8], state, true); err != nil {
				return err
			}
			data = data[8:]
		}
		if part.flagged && !unmarked {
			ext = []byte(fmt.Sprintf("<Extension><binaryData>1</binaryData><encryptLen>%d</encryptLen></Extension>", len(data)))
			data = testCrypt(state, h.Channel, data, true)
		}
		if err := writeTestFrame(conn, h, ext, data, state, true); err != nil {
			return err
		}
		if lateACK && i == 1 {
			ext := []byte("<Extension><binaryData>0</binaryData></Extension>")
			if err := writeTestFrame(conn, h, ext, []byte("<body/>"), state, false); err != nil {
				return err
			}
		}
	}
	// Keep the transport alive until cleanup closes the client and joins its reader.
	_, _ = readFrame(conn, cfg.Limits)
	return nil
}
