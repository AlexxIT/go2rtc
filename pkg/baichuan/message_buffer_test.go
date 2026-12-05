package baichuan

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"
)

func (b *previewBuffers) cached() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.slots[1] != nil {
		return 2
	}
	if b.slots[0] != nil {
		return 1
	}
	return 0
}

func bufferPreview(t *testing.T) *Preview {
	t.Helper()
	limits := testLimits(t)
	parser, err := NewMediaParser(limits)
	requireNoError(t, err)
	return &Preview{client: &Client{},
		messages: make(chan message, previewQueueMessages), queueLimit: int64(limits.MaxMediaBuffer),
		done: make(chan struct{}), parser: parser}
}

func bufferVideo() []byte {
	video := bytes.Repeat([]byte{0x55}, 24+(48<<10))
	binary.LittleEndian.PutUint32(video, mediaPFrameMin)
	copy(video[4:], "H264")
	binary.LittleEndian.PutUint32(video[8:], 48<<10)
	binary.LittleEndian.PutUint32(video[12:], 0)
	return video
}

func TestPreviewBuffersCopiedAndAdoptedOwnership(t *testing.T) {
	for _, residue := range []bool{false, true} {
		p := bufferPreview(t)
		video := bufferVideo()
		want := bytes.Clone(video[24:])
		incoming := video
		if residue {
			if _, err := p.parser.appendOwned(video[:1024]); err != nil {
				t.Fatal(err)
			}
			incoming = video[1024:]
		}
		body := p.client.readBuffers.get(16 + len(incoming))
		copy(body[:16], bytes.Repeat([]byte{0x77}, 16))
		copy(body[16:], incoming)
		p.deliver(message{extension: body[:16], payload: body[16:], recycleBody: body})
		packet, err := p.Read(context.Background())
		if err != nil || !bytes.Equal(packet.Data, want) {
			t.Fatal("preview packet changed before reuse", err)
		}
		wantCached := 0
		if residue {
			wantCached = 1
			if !bytes.Equal(body, make([]byte, len(body))) {
				t.Fatal("copied body retained extension or payload bytes")
			}
		}
		if p.client.readBuffers.cached() != wantCached {
			t.Fatal("adopted body was released or copied body was retained")
		}
		reused := p.client.readBuffers.get(len(body))
		for i := range reused {
			reused[i] = 0x99
		}
		if !bytes.Equal(packet.Data, want) {
			t.Fatal("reusing a body corrupted a previously returned packet")
		}
	}
}

func TestPreviewBuffersKeepPendingResponseBody(t *testing.T) {
	cam := newTestCamera(t, "user", "password", nil)
	client, camera := cam.client, cam.peer
	_ = camera.SetDeadline(time.Now().Add(time.Second))
	key, pending, err := client.reserve(request{command: commandPreview})
	requireNoError(t, err)
	defer client.release(key, pending)
	p := bufferPreview(t)
	p.client = client
	if err = client.addPreview(p); err != nil {
		t.Fatal(err)
	}
	video := bufferVideo()
	want := bytes.Clone(video[24:])
	wantResponse := bytes.Clone(video[1024:])
	if _, err = p.parser.appendOwned(video[:1024]); err != nil {
		t.Fatal(err)
	}
	if err = writeTestFrame(camera, header{Command: commandPreview, Sequence: key.sequence, ResponseCode: 200},
		[]byte(binaryExtensionXML), video[1024:], cipherState{}, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	packet, err := p.Read(ctx)
	if err != nil || !bytes.Equal(packet.Data, want) {
		t.Fatal("pending startup media changed", err)
	}
	select {
	case response := <-pending.response:
		if response.recycleBody != nil || !bytes.Equal(response.payload, wantResponse) || client.readBuffers.cached() != 0 {
			t.Fatal("parser recycling corrupted the pending request response")
		}
	case <-ctx.Done():
		t.Fatal("binary startup response did not complete")
	}
}
