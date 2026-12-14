package ffmpeg

import (
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/internal/exec"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

// openPipeInput attaches a local stream to stdin; exec selects the output transport.
func openPipeInput(source string, args *sourceArgs) (core.Producer, error) {
	if len(args.query["query"]) != 0 {
		return nil, errors.New("ffmpeg: input=nut does not support RTSP query parameters")
	}

	return exec.Open(source, args.String(), nil, func(w io.WriteCloser) (func(), error) {
		cons := &pipeConsumer{Consumer: nut.NewConsumer(w, nil)}
		cons.Source = source

		// Select the same first matching tracks as RTSP. Do not silently
		// discard an input codec that the NUT muxer cannot represent.
		for _, media := range cons.Medias {
			media.Codecs = []*core.Codec{{Name: core.CodecAny}}
		}

		// Only subscribe to the media kinds FFmpeg needs, as with RTSP.
		switch {
		case args.Video > 0 && args.Audio == 0:
			cons.Medias = cons.Medias[:1]
		case args.Audio > 0 && args.Video == 0:
			cons.Medias = cons.Medias[1:]
		}

		stream := args.stream

		// Exclude recursive sources before attaching input tracks.
		if err := stream.AddConsumerForProducer(cons, loopSources(stream)); err != nil {
			_ = cons.Stop()
			if cons.err != nil {
				return nil, cons.err
			}
			return nil, err
		}

		// The NUT headers must describe all selected tracks before writing.
		if cons.err == nil {
			cons.Start()
		}

		// Return cleanup even when only some of the requested tracks matched.
		// Exec calls it after the process exits without blocking Open.
		return func() {
			stream.RemoveConsumer(cons)
		}, cons.err
	})
}

// AddConsumer may succeed when only one of several requested tracks matches.
// Remember a rejected codec even if another track was attached successfully.
type pipeConsumer struct {
	*nut.Consumer
	err error
}

func (c *pipeConsumer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	err := c.Consumer.AddTrack(media, codec, track)
	if err != nil && c.err == nil {
		c.err = err
	}
	return err
}
