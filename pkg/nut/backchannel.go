package nut

import (
	"errors"
	"fmt"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// ReadMetadata reads the initial container tags before Start.
func (p *Producer) ReadMetadata() (map[string]string, error) {
	return p.demuxer.ReadMetadata()
}

// WriteSpeakerHeader announces a speaker without any outgoing media streams.
// This metadata-only NUT header is used between go2rtc processes, not FFmpeg.
func WriteSpeakerHeader(w io.Writer, audio string) error {
	m, err := newMuxer(w, nil)
	if err != nil {
		return err
	}
	if err = m.WriteMetadata("speaker", audio); err != nil {
		return err
	}

	// End metadata discovery without closing stdout or writing media frames.
	m.writeHeader(syncCode, appendFields(nil, 0, 0))
	return m.err
}

// OpenBackchannel probes a NUT pipe with an available reverse transport.
// Unlike Open, it accepts a metadata-only header announcing a speaker.
func OpenBackchannel(r io.Reader, w io.WriteCloser) (core.Producer, error) {
	prod, err := openProducer(r)
	if err != nil {
		return nil, err
	}

	if len(prod.Medias) == 0 && len(prod.tracks) != 0 {
		return nil, errors.New("nut: no supported streams")
	}

	tags, err := prod.ReadMetadata()
	if err != nil {
		return nil, err
	}
	if audio := tags["speaker"]; audio != "" {
		return NewBackchannel(prod, w, audio)
	}
	if len(prod.Medias) == 0 {
		return nil, errors.New("nut: no supported streams")
	}
	return prod, nil
}

// Backchannel adds an audio destination to a NUT producer. The reverse NUT
// stream has one fixed codec for the lifetime of the transport.
type Backchannel struct {
	*Producer

	output *Consumer
	media  *core.Media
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

	return &Backchannel{Producer: prod, output: output, media: media}, nil
}

func (p *Backchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	if media != p.media || codec != media.Codecs[0] {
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
