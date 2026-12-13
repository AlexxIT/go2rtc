package wyoming

import (
	"fmt"
	"net"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

type Backchannel struct {
	core.Connection
	api *API
}

func newBackchannel(conn net.Conn) *Backchannel {
	return &Backchannel{
		core.Connection{
			ID:         core.NewID(),
			FormatName: "wyoming",
			Medias: []*core.Media{
				{
					Kind:      core.KindAudio,
					Direction: core.DirectionSendonly,
					Codecs: []*core.Codec{
						{Name: core.CodecPCML, ClockRate: 22050, Channels: 1},
					},
					// The audio-chunk events below always carry 22.05 kHz mono PCM.
					AllowTranscode: true,
				},
			},
			Transport: conn,
		},
		NewAPI(conn),
	}
}

func (b *Backchannel) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

func (b *Backchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	sender := core.NewSender(media, codec)
	sender.Handler = func(pkt *rtp.Packet) {
		ts := time.Now().Nanosecond()
		evt := &Event{
			Type:    "audio-chunk",
			Data:    fmt.Sprintf(`{"rate":22050,"width":2,"channels":1,"timestamp":%d}`, ts),
			Payload: pkt.Payload,
		}
		_ = b.api.WriteEvent(evt)
	}

	// Keep the event metadata consistent with the transmitted samples.
	if !transcode.SameFormat(codec, track.Codec) {
		sender.Handler = transcode.Handler(codec, track.Codec, sender.Handler)
		if sender.Handler == nil {
			return fmt.Errorf("wyoming: unsupported audio transcoding")
		}
	}

	sender.HandleRTP(track)
	b.Senders = append(b.Senders, sender)
	return nil
}

func (b *Backchannel) Start() error {
	for {
		if _, err := b.api.ReadEvent(); err != nil {
			return err
		}
	}
}
