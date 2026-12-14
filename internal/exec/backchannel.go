package exec

import (
	"errors"
	"net/url"

	"github.com/AlexxIT/go2rtc/pkg/pcm/pipe"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

// Legacy backchannels announce their media in the configuration, not stdout.
// Validate the format before launching the process and attach stdin later.
func prepareBackchannel(query url.Values) (*pipe.Backchannel, error) {
	audio := query.Get("audio")
	format := query.Get("format")

	switch format {
	case "", "wav":
		return wav.NewBackchannel(nil, audio)
	case "pcm":
		return pipe.NewBackchannel(nil, audio)
	default:
		return nil, errors.New("exec: unsupported backchannel format: " + format)
	}
}
