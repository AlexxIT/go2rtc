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

// Backchannel writes one negotiated audio track to a transport and closes
// the writer on failure or Stop. The caller manages any external process.
type Backchannel struct {
	core.Connection

	// Writer may be assigned after format validation, but before AddTrack.
	Writer io.WriteCloser

	// Header is optional for raw PCM and describes the negotiated output codec.
	Header func(*core.Codec) []byte

	sent   atomic.Int64
	waiter core.Waiter
}

// NewBackchannel prepares a raw audio sink. No data is written until a track
// has been negotiated; wr may be nil during preparation.
func NewBackchannel(wr io.WriteCloser, audio string) (*Backchannel, error) {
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
				Kind:           core.KindAudio,
				Direction:      core.DirectionSendonly,
				Codecs:         []*core.Codec{codec},
				AllowTranscode: true,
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
			// Notify the transport owner of a failed write by closing the writer.
			_ = p.Writer.Close()
			p.waiter.Done(err)
		}
	}

	// Keep the input format for copy-only and automatic passthrough.
	dst := track.Codec

	// Resolve the output format only when transcoding is required.
	if media.AllowTranscode && !transcode.CanCopy(codec, dst) {
		dst = transcode.OutputCodec(codec, track.Codec)
		handler = transcode.Handler(dst, track.Codec, handler)
		if handler == nil {
			return fmt.Errorf("%s: unsupported audio transcoding", p.FormatName)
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
			err = errors.Join(err, p.Writer.Close())
			p.waiter.Done(err)
			return err
		}
	}

	sender := core.NewSender(media, dst)
	sender.Handler = handler
	sender.HandleRTP(track)
	p.Senders = append(p.Senders, sender)
	return nil
}

// Wait blocks until a write fails or Stop is called.
func (p *Backchannel) Wait() error {
	return p.waiter.Wait()
}

func (p *Backchannel) Stop() error {
	// Interrupt blocked writes before closing and joining the sender.
	err := errors.Join(p.Writer.Close(), p.Connection.Stop())
	for _, sender := range p.Senders {
		sender.Wait()
	}
	p.waiter.Done(nil)
	return err
}

func (p *Backchannel) MarshalJSON() ([]byte, error) {
	info := p.Connection
	info.Send = int(p.sent.Load())
	return json.Marshal(info)
}
