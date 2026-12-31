// Package exec manages external processes with independently owned media pipes.
// Process termination is opt-in: the zero Options value sends no signals.
package exec

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Options configures media pipes and process termination.
type Options struct {
	// Stdin and Stdout enable caller-owned pipes for writing and reading.
	// When disabled, the corresponding child stream uses the null device.
	Stdin  bool
	Stdout bool

	// Stderr receives diagnostic output in addition to the internal tail buffer.
	// The writer must return promptly and must not call Wait on this process.
	Stderr io.Writer

	// KillSignal is sent on Close or an I/O timeout. Nil skips the initial
	// signal. If delivery fails, the supervisor falls back to a forced kill.
	KillSignal os.Signal

	// KillTimeout is the delay before a forced kill on abort.
	// A positive value also works without KillSignal. A non-positive value
	// disables timed escalation, not fallback kills after signal failures.
	// On Linux, either option enables process group cleanup on natural exit.
	KillTimeout time.Duration
}

// Process represents a single successful launch. The caller must Close it,
// even after Wait, to release any unread stdout. Read and Write may run
// concurrently (one reader and one writer), as may Close, Wait and the
// deadline setters. A timed-out I/O operation closes the pipes and requests
// termination according to Options. Done does not imply that stdout has
// been fully consumed.
type Process struct {
	stdin, stdout *os.File
	stderr        tailBuffer

	readTimer, writeTimer *pipeTimer

	softKill   bool
	drainOnce  sync.Once
	drainMu    sync.Mutex
	readClosed bool
	reading    bool
	readDone   chan struct{}

	cancel context.CancelCauseFunc
	done   chan struct{}
	err    error
}

// Start launches a process without invoking a shell.
func Start(args []string, opt Options) (*Process, error) {
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("exec: empty command")
	}

	p := &Process{
		stderr:   tailBuffer{output: opt.Stderr},
		done:     make(chan struct{}),
		softKill: opt.KillSignal != nil && opt.KillSignal != os.Kill,
	}
	cmd := exec.Command(args[0], args[1:]...)
	// Do not enable platform-specific termination behavior unless requested.
	if opt.KillSignal != nil || opt.KillTimeout > 0 {
		configureProcess(cmd)
	}

	// os/exec drains stderr in a separate goroutine. WaitDelay limits how
	// long Wait can wait for EOF if a descendant keeps stderr open. The
	// signal grace period is handled separately.
	cmd.Stderr = &p.stderr
	cmd.WaitDelay = time.Second

	// Unlike Cmd.StdoutPipe, a pipe created with os.Pipe is not closed by
	// Cmd.Wait. This lets the caller read buffered output after the child
	// exits. The deferred closes release the parent copies of the child ends.
	if opt.Stdin {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		p.stdin, cmd.Stdin = w, r
		p.writeTimer = p.newPipeTimer(w)
	}

	if opt.Stdout {
		r, w, err := os.Pipe()
		if err != nil {
			p.closePipes()
			return nil, err
		}
		defer w.Close()
		p.stdout, cmd.Stdout = r, w
		p.readTimer = p.newPipeTimer(r)
	}

	if err := cmd.Start(); err != nil {
		p.closePipes()
		return nil, err
	}

	// The cancellation cause records the first request to stop the process
	// or its exit error. Only run waits for the child and publishes the result.
	ctx, cancel := context.WithCancelCause(context.Background())
	p.cancel = cancel
	go p.run(ctx, cmd, opt)
	return p, nil
}

func (p *Process) run(ctx context.Context, cmd *exec.Cmd, opt Options) {
	// Without termination options, use ordinary Wait: closing the pipes
	// must not send signals, including Linux process group cleanup.
	var err error
	if opt.KillSignal != nil || opt.KillTimeout > 0 {
		err = waitProcess(cmd, ctx.Done(), opt.KillSignal, opt.KillTimeout)
	} else {
		err = cmd.Wait()
	}

	// CancelCauseFunc preserves the first cause. A timeout or explicit
	// Close therefore takes precedence over the resulting exit error if
	// it canceled the context before waitProcess returned.
	p.cancel(err)
	p.err = context.Cause(ctx)

	// Cancellation may explain an unsuccessful exit, but it must not hide
	// errors from waiting for the child or cleaning up its resources.
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		p.err = err
	} else if p.err == context.Canceled {
		p.err = nil // intentional Close or successful exit
	}

	// The child no longer needs stdin. Keep stdout open so that the caller
	// can consume any remaining output before calling Close. If Close already
	// kept stdout open to drain during a soft stop, release it before Wait
	// returns even if a descendant still holds the write end open.
	_ = p.CloseStdin()
	if p.isReadClosed() {
		_ = closeFile(p.stdout)
	}

	// Closing done publishes err to all current and future Wait callers.
	close(p.done)
}

// Close closes media pipes and requests termination according to Options.
// With neither a signal nor a positive timeout, the child is left to exit
// on its own. Close does not wait for the grace period, but closing a
// blocking pipe can itself block on platforms without native deadlines.
// Use Wait to join the process.
func (p *Process) Close() error {
	p.abort(nil)
	return nil
}

func (p *Process) abort(cause error) {
	// Notify the waiter before closing or draining the pipes, since the close
	// itself may block until the child stops using them.
	p.cancel(cause)
	// On an intentional soft stop with native pipe deadlines, keep stdout open
	// and drain it in the background so the child can finish graceful shutdown
	// without hitting SIGPIPE or blocking on a full pipe buffer.
	if cause == nil && p.softKill && p.stdout != nil && p.readTimer == nil && !p.isDone() {
		_ = p.CloseStdin()
		p.closeStdoutSoft()
		return
	}
	p.closePipes()
}

func (p *Process) isDone() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// Done closes after the child has been reaped and stderr has been drained
// or its cleanup deadline has expired. Stdout remains owned by the caller.
func (p *Process) Done() <-chan struct{} { return p.done }

// Wait returns the exit error, the first abort cause, or nil on success or
// intentional Close. A wait or cleanup failure is reported even after Close.
// It is safe to call Wait repeatedly. The caller must drain stdout
// concurrently if the child can block on writing to it. Wait can block
// indefinitely when termination is disabled or the child ignores a signal
// and timed escalation is disabled.
func (p *Process) Wait() error {
	<-p.done
	return p.err
}

// Stderr returns a snapshot of the last 4 KiB of stderr.
func (p *Process) Stderr() string { return p.stderr.String() }

// CloseStdin sends EOF to the child without stopping it or closing stdout.
func (p *Process) CloseStdin() error {
	p.writeTimer.close()
	return closeFile(p.stdin)
}

func (p *Process) closePipes() {
	p.readTimer.close()
	_ = p.CloseStdin()
	p.drainMu.Lock()
	p.readClosed = true
	p.drainMu.Unlock()
	_ = closeFile(p.stdout)
}

func (p *Process) isReadClosed() bool {
	p.drainMu.Lock()
	closed := p.readClosed
	p.drainMu.Unlock()
	return closed
}

func (p *Process) beginRead() bool {
	p.drainMu.Lock()
	defer p.drainMu.Unlock()
	if p.readClosed {
		return false
	}
	p.reading = true
	return true
}

func (p *Process) endRead() bool {
	p.drainMu.Lock()
	closed := p.readClosed
	p.reading = false
	ch := p.readDone
	p.readDone = nil
	p.drainMu.Unlock()
	if ch != nil {
		close(ch)
	}
	return closed
}

func (p *Process) closeStdoutSoft() {
	p.drainMu.Lock()
	if p.readClosed {
		p.drainMu.Unlock()
		return
	}
	p.readClosed = true
	var waitCh chan struct{}
	if p.reading {
		waitCh = make(chan struct{})
		p.readDone = waitCh
	}
	// Wake any blocked Read without closing the fd, avoiding SIGPIPE.
	_ = p.stdout.SetReadDeadline(time.Unix(1, 0))
	p.drainMu.Unlock()

	p.drainOnce.Do(func() {
		go p.drainStdout(waitCh)
	})
}

func (p *Process) drainStdout(waitCh chan struct{}) {
	if waitCh != nil {
		<-waitCh
	}
	_ = p.stdout.SetReadDeadline(time.Time{})

	// Close stdout once the process exits in case a descendant inherited the
	// write end and keeps io.Copy from observing EOF.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-p.done:
			_ = closeFile(p.stdout)
		case <-stop:
		}
	}()

	_, _ = io.Copy(io.Discard, p.stdout)
	_ = closeFile(p.stdout)
}

// closeFile makes closing an optional pipe idempotent, including when
// multiple goroutines request cleanup concurrently.
func closeFile(f *os.File) error {
	if f != nil {
		if err := f.Close(); !errors.Is(err, os.ErrClosed) {
			return err
		}
	}
	return nil
}
