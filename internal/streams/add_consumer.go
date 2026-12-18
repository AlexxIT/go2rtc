package streams

import (
	"errors"
	"slices"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// keyframeDeferrer is a consumer that can't send packets right after AddTrack.
// It requests the keyframe itself when it can (RTSP server after PLAY).
type keyframeDeferrer interface {
	DeferKeyframe(media *core.Media, track *core.Receiver)
}

func (s *Stream) AddConsumer(cons core.Consumer) (err error) {
	defer s.stopProducers()
	return s.addConsumer(cons, cons.GetMedias(), true, nil)
}

// AddConsumerMedias - match new medias of already added consumer.
// For example, after WebRTC renegotiation (enable two-way audio).
func (s *Stream) AddConsumerMedias(cons core.Consumer, medias []*core.Media) (err error) {
	defer s.stopProducers()
	return s.addConsumer(cons, medias, false, nil)
}

// AddConsumerForProducer attaches an input for a producer that is being
// opened. Its producer lock may already be held by the caller, so unused
// producer cleanup must not run synchronously. skip lists recursive sources.
func (s *Stream) AddConsumerForProducer(cons core.Consumer, skip []string) error {
	err := s.addConsumer(cons, cons.GetMedias(), true, skip)
	go s.stopProducers()
	return err
}

func (s *Stream) addConsumer(cons core.Consumer, consMedias []*core.Media, isNew bool, skip []string) (err error) {
	// support for multiple simultaneous pending from different consumers
	consN := s.pending.Add(1) - 1
	defer s.pending.Add(-1)

	// producers can be added or removed while we are matching medias
	prods := s.getProducers()

	// Include the consumer's own source in the exclusions without modifying
	// the caller's slice.
	if info, ok := cons.(core.Info); ok {
		skip = append(slices.Clone(skip), info.GetSource())
	}

	var prodErrors = make([]error, len(prods))
	var prodMedias []*core.Media
	var prodStarts []*Producer

	// Step 1. Get consumer medias
	for _, consMedia := range consMedias {
		log.Trace().Msgf("[streams] check cons=%d media=%s", consN, consMedia)

	producers:
		for prodN, prod := range prods {
			// Skip failed and recursive sources.
			if prodErrors[prodN] != nil || slices.Contains(skip, prod.source()) {
				log.Trace().Msgf("[streams] skip cons=%d prod=%d", consN, prodN)
				continue
			}

			if err = prod.Dial(); err != nil {
				log.Trace().Err(err).Msgf("[streams] dial cons=%d prod=%d", consN, prodN)
				prodErrors[prodN] = err
				continue
			}

			// Step 2. Get producer medias (not tracks yet)
			for _, prodMedia := range prod.GetMedias() {
				log.Trace().Msgf("[streams] check cons=%d prod=%d media=%s", consN, prodN, prodMedia)
				prodMedias = append(prodMedias, prodMedia)

				// Step 3. Match consumer/producer codecs list
				// Either side may be the audio destination (backchannel).
				// Keep the advertised codec pointers for GetTrack and AddTrack.
				prodCodec, consCodec := transcode.MatchMedia(prodMedia, consMedia)
				if prodCodec == nil {
					continue
				}

				var track *core.Receiver

				switch prodMedia.Direction {
				case core.DirectionRecvonly:
					log.Trace().Msgf("[streams] match cons=%d <= prod=%d", consN, prodN)

					// Step 4. Get recvonly track from producer
					if track, err = prod.GetTrack(prodMedia, prodCodec); err != nil {
						log.Info().Err(err).Msg("[streams] can't get track")
						prodErrors[prodN] = err
						continue
					}
					// Step 5. Add track to consumer
					if err = cons.AddTrack(consMedia, consCodec, track); err != nil {
						log.Info().Err(err).Msg("[streams] can't add track")
						continue
					}
					// request keyframe for a new consumer of a running source (if supported by source)
					if consMedia.Kind == core.KindVideo && prod.started() {
						if d, ok := cons.(keyframeDeferrer); ok {
							d.DeferKeyframe(consMedia, track)
						} else {
							track.RequestKeyframe()
						}
					}

				case core.DirectionSendonly:
					log.Trace().Msgf("[streams] match cons=%d => prod=%d", consN, prodN)

					// Frigate probes the microphone for metadata only. Don't open a
					// backchannel or reconnect an already running producer.
					// https://github.com/AlexxIT/go2rtc/issues/2505
					// TODO: This is a workaround that should be replaced in the future.
					if _, ok := cons.(*probe.Probe); ok {
						break
					}

					// Step 4. Get recvonly track from consumer (backchannel)
					if track, err = cons.(core.Producer).GetTrack(consMedia, consCodec); err != nil {
						log.Info().Err(err).Msg("[streams] can't get track")
						continue
					}
					// Step 5. Add track to producer
					if err = prod.AddTrack(prodMedia, prodCodec, track); err != nil {
						log.Info().Err(err).Msg("[streams] can't add track")
						prodErrors[prodN] = err
						continue
					}
				}

				prodStarts = append(prodStarts, prod)

				if !consMedia.MatchAll() {
					break producers
				}
			}
		}
	}

	if len(prodStarts) == 0 {
		return formatError(consMedias, prodMedias, prodErrors)
	}

	if isNew {
		s.mu.Lock()
		s.consumers = append(s.consumers, cons)
		s.mu.Unlock()
	}

	// there may be duplicates, but that's not a problem
	for _, prod := range prodStarts {
		prod.start()
	}

	return nil
}

func formatError(consMedias, prodMedias []*core.Media, prodErrors []error) error {
	// 1. Return errors if any not nil
	var text string

	for _, err := range prodErrors {
		if err != nil {
			text = appendString(text, err.Error())
		}
	}

	if len(text) != 0 {
		return errors.New("streams: " + text)
	}

	// 2. Return "codecs not matched"
	if prodMedias != nil {
		var prod, cons string

		for _, media := range prodMedias {
			if media.Direction == core.DirectionRecvonly {
				for _, codec := range media.Codecs {
					prod = appendString(prod, media.Kind+":"+codec.PrintName())
				}
			}
		}

		for _, media := range consMedias {
			if media.Direction == core.DirectionSendonly {
				for _, codec := range media.Codecs {
					cons = appendString(cons, media.Kind+":"+codec.PrintName())
				}
			}
		}

		return errors.New("streams: codecs not matched: " + prod + " => " + cons)
	}

	// 3. Return unknown error
	return errors.New("streams: unknown error")
}

func appendString(s, elem string) string {
	if strings.Contains(s, elem) {
		return s
	}
	if len(s) == 0 {
		return elem
	}
	return s + ", " + elem
}
