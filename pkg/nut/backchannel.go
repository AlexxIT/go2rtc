package nut

import (
	"errors"
	"fmt"
	"io"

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
func (p *Producer) WithBackchannel(w io.WriteCloser) (core.Producer, error) {
	// Read metadata only when a reverse transport is available. The same
	// discovery path works for normal streams and metadata-only headers.
	tags, err := p.demuxer.ReadMetadata()
	if err != nil {
		return nil, err
	}
	if audio := tags["speaker"]; audio != "" {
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

func NewBackchannel(prod *Producer, w io.WriteCloser, audio string) (*Backchannel, error) {
	codec := core.ParseCodecString(audio)
	if codec == nil {
		return nil, fmt.Errorf("nut: unsupported speaker format: %s", audio)
	}
	codec.PayloadType = core.PayloadTypeRAW
	if codec.Name == core.CodecOpus {
		// NUT uses a two-channel Opus header, matching RTP Opus.
		if codec.Channels == 1 {
			return nil, fmt.Errorf("nut: unsupported speaker format: %s", audio)
		}
		codec.Channels = max(codec.Channels, 2)
	}

	s, err := codecStream(codec)
	if err != nil {
		return nil, err
	}

	media := &core.Media{
		Kind:           core.KindAudio,
		Direction:      core.DirectionSendonly,
		Codecs:         []*core.Codec{codec},
		AllowTranscode: transcode.CanTranscode(codec, codec),
	}

	output := NewConsumer(w, []*core.Media{media})
	output.streams = []Stream{s}
	prod.Medias = append(prod.Medias, media)

	return &Backchannel{Producer: prod, output: output}, nil
}

func (p *Backchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	if media != p.output.Medias[0] || codec != media.Codecs[0] {
		return core.ErrCantGetTrack
	}

	// Each microphone gets its own converter, but the pipe retains its
	// original NUT header and clock when the microphone disconnects.
	var handler core.HandlerFunc = func(packet *core.Packet) {
		p.output.writePacket(0, codec, &p.clock, packet)
	}
	if !transcode.SameFormat(codec, track.Codec) {
		if handler = transcode.Handler(codec, track.Codec, handler); handler == nil {
			return errors.New("nut: unsupported speaker transcoding")
		}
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
	}

	sender := core.NewSender(media, codec)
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
