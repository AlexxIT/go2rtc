package mjpeg

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/AlexxIT/go2rtc/internal/ffmpeg"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/magic"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
)

// CaptureJPEG renders a saved H.264 keyframe or captures one frame directly
// from the stream. The caller supplies its deadline and any cache policy.
func CaptureJPEG(ctx context.Context, stream *streams.Stream, r *http.Request, query url.Values, keyframe []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(keyframe) != 0 {
		return ffmpeg.JPEGWithQueryContext(ctx, keyframe, query)
	}
	if stream == nil {
		return nil, errors.New("stream not found")
	}

	cons := magic.NewKeyframe()
	if r != nil {
		cons.WithRequest(r)
	}
	if err := stream.AddConsumer(cons); err != nil {
		return nil, err
	}
	for _, sender := range cons.Senders {
		go sender.RequestKeyframe()
	}

	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = cons.Stop()
		close(stopped)
	})
	once := &core.OnceBuffer{}
	_, _ = cons.WriteTo(once)
	if !stop() {
		<-stopped
	}
	stream.RemoveConsumer(cons)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := once.Buffer()
	if len(b) == 0 {
		return nil, errors.New("can't get frame")
	}

	switch cons.CodecName() {
	case core.CodecH264, core.CodecH265:
		return ffmpeg.JPEGWithQueryContext(ctx, b, query)
	case core.CodecJPEG:
		return mjpeg.FixJPEG(b), nil
	default:
		return b, nil
	}
}
