package mjpeg

import (
	"context"
	"errors"
	"testing"
)

func TestCaptureJPEGCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// No process or stream should be opened for an already cancelled request.
	for _, frame := range [][]byte{nil, {0, 0, 0, 1, 0x65}} {
		b, err := CaptureJPEG(ctx, nil, nil, nil, frame)
		if len(b) != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("CaptureJPEG() = %x, %v; want context.Canceled", b, err)
		}
	}
}
