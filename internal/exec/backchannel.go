package exec

import (
	"errors"
	"io"
	"net/url"

	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

// Legacy backchannels announce their media in the configuration, not stdout.
// Validate the format before launching the process and attach stdin later.
func prepareBackchannel(query url.Values, w io.WriteCloser) (connection, error) {
	audio := query.Get("audio")
	format := query.Get("format")

	switch format {
	case "", "nut":
		return nut.NewBackchannel(nil, w, audio)
	case "wav":
		return wav.NewBackchannel(w, audio)
	case "pcm":
		return pipe.NewBackchannel(w, audio)
	default:
		return nil, errors.New("exec: unsupported backchannel format: " + format)
	}
}
