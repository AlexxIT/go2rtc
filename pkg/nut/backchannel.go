package nut

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// WriteSpeakerHeader writes a metadata-only NUT header. The caller closes
// stdout after this header; the reverse audio transport stays open.
func WriteSpeakerHeader(w io.Writer, audio string) error {
	m, err := NewMuxer(w, nil)
	if err != nil {
		return err
	}
	return m.WriteMetadata("speaker", audio)
}

// WithBackchannel attaches a reverse transport when a speaker is announced.
func (p *Producer) WithBackchannel(w io.WriteCloser, audio string) (core.Producer, error) {
	// Read metadata only when a reverse transport is available. The same
	// discovery path works for normal streams and metadata-only headers.
	tags, err := p.demuxer.ReadMetadata()
	if err != nil {
		return nil, err
	}
	if _, ok := tags["speaker"]; ok {
		return NewBackchannel(p, w, audio)
	}
	return p, nil
}

// Backchannel adds an audio destination to a NUT producer. The reverse NUT
// stream has one fixed codec for the lifetime of the transport.
type Backchannel struct {
	*Producer

	output *Consumer
	clock  inputClock
}

// NewBackchannel also supports a write-only endpoint when prod is nil.
func NewBackchannel(prod *Producer, w io.WriteCloser, audio string) (*Backchannel, error) {
	media := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionSendonly,
		Codecs:    []*core.Codec{{Name: core.CodecAny}},
	}

	if audio != "" {
		codec := core.ParseCodecString(audio)
		if codec == nil {
			return nil, fmt.Errorf("nut: unsupported speaker format: %s", audio)
		}
		media.Codecs = []*core.Codec{codec}
		media.AllowTranscode = transcode.CanTranscode(codec, codec)
	}

	output := NewConsumer(w, []*core.Media{media})
	if prod == nil {
		prod = &Producer{Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "nut",
			Protocol:   "pipe",
		}}
	}
	prod.Medias = append(prod.Medias, media)

	return &Backchannel{Producer: prod, output: output}, nil
}

func (p *Backchannel) Start() error {
	if p.demuxer == nil {
		return p.output.Wait()
	}
	return p.Producer.Start()
}

func (p *Backchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	if media != p.output.Medias[0] || !slices.Contains(media.Codecs, codec) {
		return core.ErrCantGetTrack
	}

	// A NUT header describes one concrete audio format for the entire pipe.
	// Select it from the first input track, not from a separate source probe.
	dst := track.Codec
	var stream Stream
	if len(p.Senders) != 0 {
		dst = p.Senders[0].Codec
	} else {
		if !transcode.CanCopy(codec, dst) {
			dst = transcode.OutputCodec(codec, track.Codec)
			if dst == nil {
				return errors.New("nut: unsupported speaker transcoding")
			}
		}

		dst = dst.Clone()
		dst.PayloadType = core.PayloadTypeRAW
		var err error
		if stream, err = codecStream(dst); err != nil {
			return err
		}
	}

	// Each microphone gets its own converter, but the pipe retains its
	// original NUT header and clock when the microphone disconnects.
	var handler core.HandlerFunc = func(packet *core.Packet) {
		p.output.writePacket(0, dst, &p.clock, packet)
	}
	if transcode.SameFormat(dst, track.Codec) {
		handler = depay(track.Codec, handler)
	} else if handler = transcode.Handler(dst, track.Codec, handler); handler == nil {
		return errors.New("nut: unsupported speaker transcoding")
	}

	if len(p.Senders) != 0 {
		sender := p.Senders[0]
		if sender.HasParent() {
			return errors.New("nut: speaker already in use")
		}
		sender.Close()
		sender.Wait()

		// A failed NUT transport cannot be reused.
		if p.output.err != nil {
			return p.output.err
		}

		p.clock.started = false
	} else {
		p.output.streams = []Stream{stream}
	}

	sender := core.NewSender(media, dst)
	sender.Handler = handler
	p.Senders = []*core.Sender{sender}
	p.output.Senders = p.Senders
	sender.HandleRTP(track)

	return nil
}

func (p *Backchannel) Stop() error {
	// The transport owner interrupts blocked pipe writes before Stop.
	return errors.Join(p.Producer.Stop(), p.output.Stop())
}
