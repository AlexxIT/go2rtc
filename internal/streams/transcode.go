package streams

import (
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type transcoder struct {
	name   string
	output *core.Codec
	open   func(*Stream, *core.Codec) (core.Producer, error)
}

var (
	transcoders   []transcoder
	transcodersMu sync.Mutex
)

// AddTranscoder registers a fallback for cameras that cannot use a direct
// track or native conversion. No encoder command is exposed as a stream URL.
func AddTranscoder(name string, output *core.Codec, open func(*Stream, *core.Codec) (core.Producer, error)) {
	transcodersMu.Lock()
	transcoders = append(transcoders, transcoder{name, output, open})
	transcodersMu.Unlock()
}

// matchTranscoder adds a backchannel media of the consumer to a transcoder
// whose output one of the stream's sources accepts, and returns it.
func (s *Stream) matchTranscoder(cons core.Consumer, consMedia *core.Media, prodMedias []*core.Media) *Producer {
	mic, ok := cons.(core.Producer)
	if !ok {
		return nil
	}
	transcodersMu.Lock()
	list := append([]transcoder(nil), transcoders...)
	transcodersMu.Unlock()

	for _, t := range list {
		output := acceptedCodec(prodMedias, t.output)
		if output == nil {
			continue
		}

		prod := s.transcoder(t, output)
		if err := prod.Dial(); err != nil {
			log.Warn().Err(err).Str("transcoder", t.name).Msg("[streams] can't start transcoder")
			continue
		}

		for _, prodMedia := range prod.GetMedias() {
			prodCodec, consCodec := prodMedia.MatchMedia(consMedia)
			if prodCodec == nil {
				continue
			}

			track, err := mic.GetTrack(consMedia, consCodec)
			if err != nil {
				log.Info().Err(err).Msg("[streams] can't get track")
				continue
			}
			if err = prod.AddTrack(prodMedia, prodCodec, track); err != nil {
				log.Info().Err(err).Msg("[streams] can't add track")
				continue
			}

			log.Debug().Str("transcoder", t.name).Msg("[streams] backchannel through transcoder")
			return prod
		}
	}

	return nil
}

// transcoder returns the stream's producer for a transcoder, one per stream.
func (s *Stream) transcoder(t transcoder, output *core.Codec) *Producer {
	url := "transcode:" + t.name + "#output=" + output.String()

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, prod := range s.transcoders {
		if prod.source() == url {
			return prod
		}
	}

	prod := &Producer{url: url, factory: func() (core.Producer, error) { return t.open(s, output) }}
	s.transcoders = append(s.transcoders, prod)
	return prod
}

// acceptedCodec returns the codec of a source that takes backchannel audio
// matching codec, or nil.
func acceptedCodec(medias []*core.Media, codec *core.Codec) *core.Codec {
	for _, media := range medias {
		if media.Kind != core.KindAudio || media.Direction != core.DirectionSendonly {
			continue
		}
		if accepted := media.MatchCodec(codec); accepted != nil {
			return accepted
		}
	}
	return nil
}
