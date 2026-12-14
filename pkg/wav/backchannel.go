package wav

import (
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
)

// NewBackchannel prepares a WAV sink without writing to the transport.
// The header is generated later from the codec selected during AddTrack.
func NewBackchannel(wr io.WriteCloser, audio string) (*pipe.Backchannel, error) {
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
			for _, rate := range []uint32{8000, 16000, 24000, 32000, 44100, 48000} {
				for _, channels := range []uint8{0, 1} {
					codecs = append(codecs, &core.Codec{Name: name, ClockRate: rate, Channels: channels})
				}
			}
		}
	}

	return &pipe.Backchannel{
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
