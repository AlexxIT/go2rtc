package exec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/magic"
)

func handlePipe(source string, args []string, query url.Values) (core.Producer, error) {
	opt := processOptions(query)
	opt.Stdout = true

	if log.Debug().Enabled() {
		opt.Stderr = &logWriter{debug: true}
	}

	log.Debug().Strs("args", args).Msg("[exec] run pipe")
	started := time.Now()

	process, err := exec.Start(args, opt)
	if err != nil {
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}

	// Keep the process alive only if we can return a usable producer.
	prod, err := openPipe(process, query)
	if err != nil {
		err = finishPipe(process, err)
		log.Error().Err(err).Str("source", source).Send()

		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, errors.New("exec: timeout")
		}
		return nil, err
	}

	info, ok := prod.(core.Info)
	if !ok {
		return nil, finishPipe(process, errors.New("exec: missing producer info"))
	}
	info.SetProtocol("pipe")
	setRemoteInfo(info, source, args)

	log.Debug().Stringer("launch", time.Since(started)).Msg("[exec] run pipe")

	return &pipeProducer{Producer: prod, Info: info, process: process}, nil
}

func openPipe(process *exec.Process, query url.Values) (core.Producer, error) {
	// Empty, zero or invalid - default, negative - disabled, positive - custom.
	timeout, _ := ParseDuration(query.Get("starttimeout"))
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	rd := core.NewTimeoutReaderSize(process, 0, core.BufferSize)

	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
		if err := rd.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}

	prod, err := magic.Open(rd)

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

	rd.Timeout = ioTimeout(query)

	return prod, nil
}

func ioTimeout(query url.Values) time.Duration {
	timeout, _ := ParseDuration(query.Get("timeout"))
	if timeout == 0 {
		timeout = core.ConnDeadline
	}
	return timeout
}

// finishPipe stops and reaps the process before returning to streams. EOF
// alone does not mean the child has exited; it may have only closed stdout.
func finishPipe(process *exec.Process, err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// Give a normally exiting child a short chance to publish its exit
		// status and final stderr. Never wait indefinitely for EOF to exit.
		select {
		case <-process.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}

	_ = process.Close()
	waitErr := process.Wait()

	if waitErr != nil && !errors.Is(err, waitErr) {
		err = errors.Join(err, waitErr)
	}
	if err == nil {
		return nil
	}

	if stderr := strings.TrimSpace(process.Stderr()); stderr != "" {
		return fmt.Errorf("exec/pipe: %w\n%s", err, stderr)
	}
	return fmt.Errorf("exec/pipe: %w", err)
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
	return finishPipe(p.process, p.Producer.Start())
}

func (p *pipeProducer) Stop() error {
	_ = p.process.Close()
	return errors.Join(p.Producer.Stop(), p.process.Wait())
}

func (p *pipeProducer) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.Producer)
}
