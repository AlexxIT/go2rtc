package wav

import (
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

// NewBackchannel prepares a WAV sink without writing to the transport.
// The header is generated later from the codec selected during AddTrack.
func NewBackchannel(wr io.WriteCloser, audio string) (*pipe.Backchannel, error) {
	media := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionSendonly,
	}
	if audio != "" {
		codec := core.ParseCodecString(audio)
		if codec == nil || Header(codec) == nil {
			return nil, errors.New("wav: unsupported audio format: " + audio)
		}
		media.Codecs = []*core.Codec{codec}
		media.AllowTranscode = transcode.CanTranscode(codec, codec)
	} else {
		// The WAV header describes the actual input format.
		media.Codecs = []*core.Codec{
			{Name: core.CodecPCMA},
			{Name: core.CodecPCMU},
			{Name: core.CodecPCML},
		}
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
