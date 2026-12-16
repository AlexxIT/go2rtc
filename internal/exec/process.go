package exec

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
)

// processOptions enables termination for go2rtc sources. Unlike pkg/exec,
// an exec source must stop its process by default to allow reconnection.
func processOptions(query url.Values) exec.Options {
	opt := exec.Options{KillSignal: os.Kill}
	if sig := core.Atoi(query.Get("killsignal")); sig > 0 {
		opt.KillSignal = syscall.Signal(sig)
	}

	// Zero selects the default grace period, while a negative value
	// disables escalation. pkg/exec itself has no implicit grace period.
	d, _ := ParseDuration(query.Get("killtimeout"))
	if d == 0 {
		d = 5 * time.Second
	}
	opt.KillTimeout = d

	if log.Trace().Enabled() {
		opt.Stderr = &logWriter{}
	}

	return opt
}

// startTimeout is the shared input and output startup budget. A synchronous
// input callback is not interruptible; its elapsed time reduces the output budget.
// Missing, zero or invalid values select the default; negative disables it.
func startTimeout(query url.Values) time.Duration {
	timeout, _ := ParseDuration(query.Get("starttimeout"))
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return timeout
}

// ioTimeout controls streaming reads and writes, with the same value
// semantics as startTimeout. It does not change protocol handshake deadlines.
func ioTimeout(query url.Values) time.Duration {
	timeout, _ := ParseDuration(query.Get("timeout"))
	if timeout == 0 {
		timeout = core.ConnDeadline
	}
	return timeout
}

// finishProcess stops and reaps the process before returning to streams. EOF
// alone does not mean the child has exited; it may have only closed its output.
func finishProcess(process *exec.Process, err error, transport string) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// Give a normally exiting child a short chance to publish its exit
		// status and final stderr before requesting termination.
		select {
		case <-process.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}

	// Close requests termination; Wait joins the process and drains stderr.
	// An explicitly disabled escalation timeout may allow Wait to block.
	_ = process.Close()
	return processError(process, err, transport)
}

// processError joins the child after shutdown and combines its final status
// with the media or startup error. Wait is safe to call more than once.
func processError(process *exec.Process, err error, transport string) error {
	waitErr := process.Wait()

	if waitErr != nil && !errors.Is(err, waitErr) {
		err = errors.Join(err, waitErr)
	}
	if err == nil {
		return nil
	}

	// Include the final diagnostics without losing errors.Is/As support.
	if stderr := strings.TrimSpace(process.Stderr()); stderr != "" {
		return fmt.Errorf("exec/%s: %w\n%s", transport, err, stderr)
	}
	return fmt.Errorf("exec/%s: %w", transport, err)
}

// finishStartup retains the legacy timeout prefix, cause and final stderr.
func finishStartup(process *exec.Process, err error, transport string) error {
	err = finishProcess(process, err, transport)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("exec: timeout: %w", err)
	}
	return err
}

// logWriter forwards stderr at trace level. pkg/exec keeps its own stderr tail.
type logWriter struct{}

func (l *logWriter) Write(p []byte) (int, error) {
	if b := trimSpace(p); b != nil {
		log.Trace().Msgf("[exec] %s", b)
	}
	return len(p), nil
}

func trimSpace(b []byte) []byte {
	start := 0
	stop := len(b)
	for ; start < stop; start++ {
		if b[start] >= ' ' {
			break // trim all ASCII before 0x20
		}
	}
	for ; ; stop-- {
		if stop == start {
			return nil // skip empty output
		}
		if b[stop-1] > ' ' {
			break // trim all ASCII before 0x21
		}
	}
	return b[start:stop]
}

// ParseDuration accepts legacy integer seconds and Go duration strings.
// Callers decide the default and the meaning of negative values.
func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("invalid duration")
	}
	if i, err := strconv.Atoi(s); err == nil {
		return time.Duration(i) * time.Second, nil
	}
	return time.ParseDuration(s)
}
