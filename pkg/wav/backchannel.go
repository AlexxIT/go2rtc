package wav

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

func NewBackchannel(wr pcm.PipeWriter, audio string) (*pcm.Backchannel, error) {
	var codecs []*core.Codec
	if audio != "" {
		codec := core.ParseCodecString(audio)
		if codec == nil || Header(codec) == nil {
			return nil, errors.New("wav: unsupported audio format: " + audio)
		}
		codecs = []*core.Codec{codec}
	} else {
		// Codec.Match treats zero on the remote side as a wildcard only.
		// Advertise concrete formats rather than changing global matching.
		for _, name := range []string{core.CodecPCMA, core.CodecPCMU, core.CodecPCML} {
			for _, rate := range []uint32{8000, 16000, 22050, 24000, 32000, 44100, 48000, 11025, 12000, 88200, 96000} {
				for _, channels := range []uint8{0, 1, 2} {
					codecs = append(codecs, &core.Codec{Name: name, ClockRate: rate, Channels: channels})
				}
			}
		}
	}

	return &pcm.Backchannel{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "wav",
			Protocol:   "pipe",
			Medias: []*core.Media{{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs:    codecs,
			}},
		},
		Writer: wr,
		Header: Header,
	}, nil
}
