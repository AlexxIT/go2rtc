package pipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// PipeWriter is an open writable destination. Close interrupts
// writes and requests shutdown; Wait joins the destination. Both methods
// must support concurrent and repeated calls.
type PipeWriter interface {
	io.WriteCloser
	Wait() error
}

type Backchannel struct {
	core.Connection

	Writer PipeWriter
	Header func(*core.Codec) []byte

	sent atomic.Int64
}

func NewBackchannel(wr PipeWriter, audio string) (*Backchannel, error) {
	var codec *core.Codec
	if audio == "" {
		codec = &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	} else if codec = core.ParseCodecString(audio); codec == nil {
		return nil, errors.New("pcm: unsupported audio format: " + audio)
	}

	return &Backchannel{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "pcm",
			Protocol:   "pipe",
			Medias: []*core.Media{{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs:    []*core.Codec{codec},

				// Only concrete formats supported by the PCM converter.
				AllowTranscode: transcode.CanTranscode(codec, codec),
			}},
		},
		Writer: wr,
	}, nil
}

func (p *Backchannel) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

func (p *Backchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	if len(p.Senders) != 0 {
		return fmt.Errorf("%s: backchannel cannot add another track", p.FormatName)
	}

	handler := func(packet *core.Packet) {
		n, err := p.Writer.Write(packet.Payload)
		p.sent.Add(int64(n))
		if err != nil {
			_ = p.Writer.Close()
		}
	}

	// Copy-only consumers use the original track format because
	// the negotiated codec may contain wildcard parameters.
	dst := track.Codec

	if media.AllowTranscode {
		dst = codec

		// Codec negotiation has already checked conversion support.
		// Avoid converting identical formats.
		if !transcode.SameFormat(dst, track.Codec) {
			handler = transcode.Handler(dst, track.Codec, handler)
			if handler == nil {
				return fmt.Errorf("%s: unsupported audio transcoding", p.FormatName)
			}
		}
	}

	// Write the container header for the actual output format
	// before any audio reaches the transport.
	if p.Header != nil {
		b := p.Header(dst)
		if len(b) == 0 {
			return fmt.Errorf("%s: unsupported backchannel header format", p.FormatName)
		}

		n, err := p.Writer.Write(b)
		p.sent.Add(int64(n))
		if err != nil {
			return errors.Join(err, p.Writer.Close(), p.Writer.Wait())
		}
	}

	sender := core.NewSender(media, dst)
	sender.Handler = handler
	sender.HandleRTP(track)
	p.Senders = append(p.Senders, sender)
	return nil
}

func (p *Backchannel) Start() error {
	// The transport is already open. Keep tracks for streams.reconnect.
	return errors.Join(p.Writer.Wait(), p.Writer.Close())
}

func (p *Backchannel) Stop() error {
	// Interrupt blocked writes before closing and joining the sender.
	err := errors.Join(p.Writer.Close(), p.Connection.Stop())
	for _, sender := range p.Senders {
		sender.Wait()
	}
	return errors.Join(err, p.Writer.Wait())
}

func (p *Backchannel) MarshalJSON() ([]byte, error) {
	info := p.Connection
	info.Send = int(p.sent.Load())
	return json.Marshal(info)
}
