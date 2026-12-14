package exec

import (
	"net/url"
	"os"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/magic"
)

func openPipe(process *exec.Process, query url.Values) (core.Producer, error) {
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

	// Subsequent transport reads get a fresh deadline; buffered reads do not.
	rd.Timeout = ioTimeout(query)

	return prod, nil
}

// Closing stdin must not close the process or discard unread stdout.
type pipeInput struct {
	*exec.Process
}

func (p pipeInput) Close() error {
	return p.CloseStdin()
}
