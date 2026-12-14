package exec

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/magic"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

// handlePipe starts a stdout producer and transfers ownership only after probing.
func handlePipe(source string, args []string, query url.Values, input Input) (core.Producer, error) {
	log.Debug().Strs("args", args).Msg("[exec] run pipe")
	started := time.Now()

	process, err := startProcess(args, query, "pipe", input)
	if err != nil {
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}

	// Keep the process alive only if we can return a usable producer.
	prod, err := openPipe(process, query, input == nil)
	if err != nil {
		err = finishStartup(process, err, "pipe")
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}

	info, ok := prod.(core.Info)
	if !ok {
		return nil, finishProcess(process, errors.New("exec: missing producer info"), "pipe")
	}
	info.SetProtocol("pipe")
	setRemoteInfo(info, source, args)

	log.Debug().Stringer("launch", time.Since(started)).Msg("[exec] run pipe")

	p := &pipeProducer{Producer: prod, Info: info, process: process}
	if cons, ok := prod.(*nut.Backchannel); ok {
		return &pipeBackchannel{pipeProducer: p, consumer: cons}, nil
	}
	return p, nil
}

func openPipe(process *exec.Process, query url.Values, autoBackchannel bool) (core.Producer, error) {
	timeout := startTimeout(query)

	// Buffer transport reads, but do not renew the absolute startup deadline.
	rd := core.NewTimeoutReaderSize(process, 0, core.BufferSize)

	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
		if err := rd.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}

	var prod core.Producer
	var err error
	if autoBackchannel {
		prod, err = openBackchannel(rd, process, query)
	} else {
		prod, err = magic.Open(rd)
	}

	// Buffered data may let the probe finish after the pipe deadline.
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return nil, os.ErrDeadlineExceeded
	}
	if err != nil {
		return nil, err
	}

	// The startup deadline must not affect subsequent streaming reads.
	if !deadline.IsZero() {
		if err = rd.SetReadDeadline(time.Time{}); err != nil {
			return nil, err
		}
	}

	// Subsequent transport reads get a fresh deadline; buffered reads do not.
	rd.Timeout = ioTimeout(query)

	return prod, nil
}

// pipeProducer owns the process independently of the media tracks. Streams
// moves tracks to the next producer before calling Stop on the old one.
type pipeProducer struct {
	core.Producer
	core.Info
	process *exec.Process
}

func (p *pipeProducer) Start() error {
	// Reap the old process before streams attempts to open a replacement.
	// Do not stop the embedded producer here: its tracks are still needed.
	return finishProcess(p.process, p.Producer.Start(), "pipe")
}

func (p *pipeProducer) Stop() error {
	// Interrupt blocked I/O before stopping media tracks and joining the child.
	_ = p.process.Close()
	return errors.Join(p.Producer.Stop(), p.process.Wait())
}

func (p *pipeProducer) MarshalJSON() ([]byte, error) {
	// Keep the demuxer's original JSON representation instead of exposing the wrapper.
	return json.Marshal(p.Producer)
}

// Only sources without an explicit input callback may use stdin as a speaker.
func openBackchannel(rd core.PeekReader, process *exec.Process, query url.Values) (core.Producer, error) {
	b, err := rd.Peek(4)
	if err != nil {
		return nil, err
	}

	var prod core.Producer
	if string(b) == nut.Signature {
		w := core.NewTimeoutWriter(pipeInput{process}, ioTimeout(query))
		prod, err = nut.OpenBackchannel(rd, w)
	} else {
		prod, err = magic.Open(rd)
	}
	if err != nil {
		return nil, err
	}

	// Non-speaker sources do not own stdin after probing.
	if _, ok := prod.(*nut.Backchannel); !ok {
		_ = process.CloseStdin()
	}
	return prod, nil
}

// Do not expose the Consumer interface on ordinary stdout producers.
type pipeBackchannel struct {
	*pipeProducer
	consumer core.Consumer
}

func (p *pipeBackchannel) Start() error {
	medias := p.GetMedias()
	if len(medias) == 1 && medias[0].Direction == core.DirectionSendonly {
		// A speaker-only child sends no stdout frames after discovery.
		// Wait for its exit instead of applying a streaming read timeout.
		return finishProcess(p.process, p.process.Wait(), "pipe")
	}
	return p.pipeProducer.Start()
}

func (p *pipeBackchannel) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	return p.consumer.AddTrack(media, codec, track)
}
