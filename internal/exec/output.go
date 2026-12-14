package exec

import (
	"errors"
	"fmt"
	"io"
	"net/url"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

const outputSpeakerCodec = "PCML/16000"

// outputNUT writes a stream as NUT until the output fails or is stopped.
func outputNUT(stream *streams.Stream, query url.Values, r io.ReadCloser, w io.WriteCloser) error {
	medias, speaker, err := outputMedias(query)
	if err != nil {
		return err
	}

	if speaker && len(medias) == 0 {
		// Announce the speaker before waiting for reverse audio on stdin.
		defer w.Close()
		defer r.Close()
		if err = nut.WriteSpeakerHeader(w, outputSpeakerCodec); err != nil {
			return err
		}
		if err = outputSpeaker(stream, r); errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}

	cons := nut.NewConsumer(w, medias)
	if speaker {
		cons.Metadata = map[string]string{"speaker": outputSpeakerCodec}
	}

	if err = stream.AddConsumer(cons); err != nil {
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
	*nut.Producer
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

func outputMedias(query url.Values) ([]*core.Media, bool, error) {
	if len(query) == 0 {
		return nil, false, nil // NUT defaults: one compatible video and audio track.
	}

	for key, values := range query {
		if key != core.KindVideo && key != core.KindAudio && key != "speaker" {
			return nil, false, fmt.Errorf("output: unsupported filter: %s", key)
		}
		if len(values) != 1 {
			return nil, false, fmt.Errorf("output: multiple %s tracks are not supported", key)
		}
	}

	var medias []*core.Media
	for _, kind := range []string{core.KindVideo, core.KindAudio} {
		if values, ok := query[kind]; ok {
			media := core.ParseQuery(url.Values{kind: values})[0]
			if media.MatchAll() {
				return nil, false, fmt.Errorf("output: multiple %s tracks are not supported", kind)
			}
			medias = append(medias, media)
		}
	}
	if len(medias) == 0 && !query.Has("speaker") {
		return nil, false, fmt.Errorf("output: no media filters")
	}
	return medias, query.Has("speaker"), nil
}
