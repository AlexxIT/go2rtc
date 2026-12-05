package exec

import (
	"errors"
	"os"
	"sync"
	"time"
)

// pipeTimer emulates deadlines on pipes without native deadline support.
// It is only allocated for such pipes. One I/O operation may be active at a
// time, but the deadline may be changed or cleared from another goroutine.
// A timeout is terminal; closing the pipes is used to interrupt blocking I/O.
type pipeTimer struct {
	p *Process

	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	active   bool
	expired  bool
	closed   bool
}

// Probe deadline support without setting a deadline. A nil timer means
// the pipe handles deadlines natively; begin, end and close accept nil.
func (p *Process) newPipeTimer(f *os.File) *pipeTimer {
	if errors.Is(f.SetDeadline(time.Time{}), os.ErrNoDeadline) {
		return &pipeTimer{p: p}
	}
	return nil
}

// set replaces the absolute deadline, even during an active operation.
// An expired timer cannot be reset because its pipes are being closed.
func (d *pipeTimer) set(t time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.closed || d.expired {
		return os.ErrClosed
	}

	d.deadline = t
	d.reset()
	return nil
}

// begin checks deadlines that expired while idle, then arms the timer
// only for the duration of a blocking operation.
func (d *pipeTimer) begin() error {
	if d == nil {
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.expired {
		return os.ErrDeadlineExceeded
	}
	if d.closed {
		return os.ErrClosed
	}
	if !d.deadline.IsZero() && !time.Now().Before(d.deadline) {
		d.expired = true
		d.p.cancel(os.ErrDeadlineExceeded)
		return os.ErrDeadlineExceeded
	}

	d.active = true
	d.reset()
	return nil
}

// end stops the active timer without clearing the absolute deadline.
// If the timer fired, report a deadline error instead of the error
// caused by closing the pipe.
func (d *pipeTimer) end(err error) error {
	if d == nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.active = false
	d.stop()
	if d.expired {
		return os.ErrDeadlineExceeded
	}
	return err
}

// reset runs with mu held. A timer is needed only during an active operation;
// an expired deadline while idle is checked by the next operation instead.
func (d *pipeTimer) reset() {
	d.stop()
	if !d.active || d.deadline.IsZero() {
		return
	}

	// The callback takes mu before reading timer, so it cannot observe
	// the captured variable before the assignment below has completed.
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(d.deadline), func() {
		d.mu.Lock()
		if d.timer != timer {
			// The deadline was changed or the operation already completed.
			d.mu.Unlock()
			return
		}

		d.timer = nil
		d.expired = true
		// Publish the cause before unlocking. Closing a blocking pipe may
		// require the process to exit, so notify its waiter first.
		d.p.cancel(os.ErrDeadlineExceeded)
		d.mu.Unlock()

		// Release mu before closing either pipe: closePipes also locks timers.
		d.p.closePipes()
	})
	d.timer = timer
}

// stop runs with mu held. Clearing the pointer also invalidates a callback
// that has already started but is still waiting for mu.
func (d *pipeTimer) stop() {
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
}

// close permanently disables the timer. Preserve expired so an active
// operation can still report its original timeout.
func (d *pipeTimer) close() {
	if d == nil {
		return
	}

	d.mu.Lock()
	d.closed = true
	d.stop()
	d.mu.Unlock()
}
