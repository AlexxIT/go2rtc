package exec

import (
	"errors"
	"io"
	"net/url"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

const outputSpeakerCodec = "PCML/16000"

// outputNUT writes a stream as NUT until the output fails or is stopped.
func outputNUT(stream *streams.Stream, query url.Values, r io.ReadCloser, w io.WriteCloser) error {
	medias := core.ParseQuery(query)
	speaker := query.Has("speaker")

	if speaker && len(medias) == 0 {
		// A metadata-only NUT header ends at stdout EOF. The parent can
		// discover the speaker before either side waits for reverse audio.
		defer r.Close()
		if err := errors.Join(nut.WriteSpeakerHeader(w, outputSpeakerCodec), w.Close()); err != nil {
			return err
		}
		err := outputSpeaker(stream, r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}

	cons := nut.NewConsumer(w, medias)
	if speaker {
		cons.Metadata = map[string]string{"speaker": outputSpeakerCodec}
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
				log.Debug().Err(err).Msg("[exec] output speaker")
			}
		}()
	}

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

	prod, err := nut.Open(r)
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
