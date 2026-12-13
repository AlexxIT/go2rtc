package ffmpeg

import (
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/exec"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func newProducer(source string) (core.Producer, error) {
	args := parseArgs(source[7:])

	// Auto selection opens the actual FFmpeg producer once the output
	// codec is known. Its rewritten URL selects the input transport.
	if slices.Contains(args.Codecs, "auto") {
		return NewProducer(source)
	}
	if args.stream == nil {
		return streams.GetProducer("exec:" + args.String())
	}

	stream := args.stream

	if len(args.query["query"]) != 0 {
		return nil, errors.New("ffmpeg: input=nut does not support RTSP query parameters")
	}

	return exec.Open(source, args.String(), nil, func(w io.WriteCloser, done <-chan struct{}) error {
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

		if err := stream.AddConsumerForProducer(cons, loopSources(stream)); err != nil {
			_ = cons.Stop()
			if cons.err != nil {
				return cons.err
			}
			return err
		}

		// The NUT headers must describe all selected tracks before writing.
		if cons.err == nil {
			cons.Start()
		}

		// Even a partially attached input must be removed after process exit.
		// Never wait for producer locks in this callback.
		go func() {
			<-done
			stream.RemoveConsumer(cons)
		}()

		return cons.err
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

// loopSources excludes dependencies that would lead back to the input stream.
// Acyclic FFmpeg chains are valid. Compare stream pointers to handle aliases.
func loopSources(stream *streams.Stream) (skip []string) {
	for _, source := range stream.Sources() {
		if dependsOn(ffmpegStream(source), stream, make(map[*streams.Stream]bool)) {
			skip = append(skip, source)
		}
	}
	return
}

func dependsOn(stream, target *streams.Stream, seen map[*streams.Stream]bool) bool {
	if stream == nil || seen[stream] {
		return false
	}
	if stream == target {
		return true
	}

	seen[stream] = true
	for _, source := range stream.Sources() {
		if dependsOn(ffmpegStream(source), target, seen) {
			return true
		}
	}
	return false
}

// Only FFmpeg sources with named inputs create these dependencies.
func ffmpegStream(source string) *streams.Stream {
	name, ok := strings.CutPrefix(source, "ffmpeg:")
	if !ok {
		return nil
	}

	name, _, _ = strings.Cut(name, "#")
	if strings.Contains(name, "://") {
		return nil
	}

	return streams.Get(name)
}
