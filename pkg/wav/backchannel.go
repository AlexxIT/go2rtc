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
	media := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{
			{Name: core.CodecPCMA},
			{Name: core.CodecPCMU},
			{Name: core.CodecPCML},
		},
		AllowTranscode: true,
	}

	if audio != "" {
		codec := core.ParseCodecString(audio)

		// WAV supports little-endian PCM and G.711. A zero rate is automatic.
		if codec == nil || media.MatchCodec(codec) == nil ||
			codec.ClockRate != 0 && Header(codec) == nil {
			return nil, errors.New("wav: unsupported audio format: " + audio)
		}

		media.Codecs = []*core.Codec{codec}
	}

	return &pipe.Backchannel{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "wav",
			Protocol:   "pipe",
			Medias:     []*core.Media{media},
		},
		Writer: wr,
		Header: Header,
	}, nil
}
