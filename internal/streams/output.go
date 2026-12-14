package streams

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

const outputSpeakerCodec = "PCML/16000"

func Start() {
	if app.Output == "" {
		return
	}

	if err := output(app.Output, os.Stdin, os.Stdout); err != nil {
		log.Fatal().Err(err).Send()
	}
	os.Exit(0)
}

// output writes a named stream as NUT until the output fails or is stopped.
func output(target string, r io.ReadCloser, w io.WriteCloser) error {
	name, rawQuery, _ := strings.Cut(target, "?")
	medias, speaker, err := outputMedias(rawQuery)
	if err != nil {
		return err
	}

	stream := Get(name)
	if stream == nil {
		return fmt.Errorf("output: stream not found: %s", name)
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
				log.Debug().Err(err).Msg("[streams] output speaker")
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

func outputSpeaker(stream *Stream, r io.ReadCloser) error {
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

func outputMedias(rawQuery string) ([]*core.Media, bool, error) {
	if rawQuery == "" {
		return nil, false, nil // NUT defaults: one compatible video and audio track.
	}

	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, false, err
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
