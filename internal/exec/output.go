package exec

import (
	"errors"
	"io"
	"net/url"
	"os"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/wav"
	"github.com/mattn/go-isatty"
)

// outputNUT writes a stream as NUT until the output fails or is stopped.
func outputNUT(stream *streams.Stream, query url.Values, r io.ReadCloser, w io.WriteCloser) error {
	medias := core.ParseQuery(query)
	speaker := query.Has("speaker")

	if speaker && len(medias) == 0 {
		defer r.Close()

		// A metadata-only NUT header followed by EOF allows the parent to
		// discover the speaker. Skip binary output on interactive terminals.
		if f, ok := w.(*os.File); !ok || !isatty.IsTerminal(f.Fd()) {
			err := nut.WriteSpeakerHeader(w, "")
			if err = errors.Join(err, w.Close()); err != nil {
				return err
			}
		}

		err := outputSpeaker(stream, r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}

	cons := nut.NewConsumer(w, medias)
	if speaker {
		cons.Metadata = map[string]string{"speaker": ""}
	}

	if err := stream.AddConsumer(cons); err != nil {
		_ = cons.Stop()
		return err
	}
	defer stream.RemoveConsumer(cons)

	cons.Start()

	if speaker {
		// Do not wait for stdin before starting stdout: the parent discovers
		// the speaker in the output header before it can send audio.
		defer r.Close()
		go func() {
			if err := outputSpeaker(stream, r); err != nil && !errors.Is(err, io.EOF) {
				log.Warn().Err(err).Msg("[exec] output speaker")
			}
		}()
	}

	return cons.Wait()
}

// outputWAV writes a single audio track with a streaming WAV header.
func outputWAV(stream *streams.Stream, query url.Values, _ io.ReadCloser, w io.WriteCloser) error {
	cons, err := wav.NewBackchannel(w, query.Get("audio"))
	if err != nil {
		return err
	}

	if err = stream.AddConsumer(cons); err != nil {
		_ = cons.Stop()
		return err
	}
	defer stream.RemoveConsumer(cons)

	return cons.Wait()
}

// The stdin producer is a recvonly consumer in the camera's media graph.
// Attach it only when audio arrives, using normal backchannel negotiation
// so reconnect can restore the track.
type outputSpeakerConsumer struct {
	core.Producer
}

func (c *outputSpeakerConsumer) AddTrack(*core.Media, *core.Codec, *core.Receiver) error {
	return core.ErrCantGetTrack
}

func outputSpeaker(stream *streams.Stream, r io.ReadCloser) error {
	defer r.Close()

	// Accept both NUT from another go2rtc instance and WAV from FFmpeg.
	prod, err := format.Open(core.NewBufferedReaderSize(r, core.BufferSize))
	if err != nil {
		return err
	}

	cons := &outputSpeakerConsumer{prod}
	if err = stream.AddConsumer(cons); err != nil {
		_ = cons.Stop()
		return err
	}
	defer stream.RemoveConsumer(cons)

	return cons.Start()
}
