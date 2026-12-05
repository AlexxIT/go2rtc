package exec

import (
	"errors"
	"net/url"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

func handleBackchannel(source string, args []string, query url.Values) (core.Producer, error) {
	var prod *pcm.Backchannel
	var err error

	audio := query.Get("audio")
	format := query.Get("format")

	switch format {
	case "", "wav":
		prod, err = wav.NewBackchannel(nil, audio)
	case "pcm":
		prod, err = pcm.NewBackchannel(nil, audio)
	default:
		err = errors.New("exec: unsupported backchannel format: " + format)
	}
	if err != nil {
		return nil, err
	}

	opt := processOptions(query)
	opt.Stdin = true
	if log.Debug().Enabled() {
		opt.Stderr = &logWriter{}
	}

	log.Debug().Strs("args", args).Msg("[exec] run backchannel")
	started := time.Now()
	process, err := exec.Start(args, opt)
	if err != nil {
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}

	prod.Writer = &backchannelWriter{
		TimeoutWriter: core.NewTimeoutWriter(process, ioTimeout(query)),
		process:       process,
	}
	setRemoteInfo(prod, source, args)

	log.Debug().Stringer("launch", time.Since(started)).Msg("[exec] run backchannel")
	return prod, nil
}

// TimeoutWriter supplies Write and Close. Wait joins the child and includes
// its final diagnostics, without exposing process management to pkg/pcm.
type backchannelWriter struct {
	*core.TimeoutWriter
	process *exec.Process
}

func (t *backchannelWriter) Wait() error {
	return finishProcess(t.process, t.process.Wait(), "backchannel")
}
