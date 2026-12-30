package exec

import (
	"errors"
	"os"
	"time"
)

// Read reads from the child stdout, including buffered output after Wait.
// Stdout must be enabled in Options. A deadline error aborts both media pipes.
func (p *Process) Read(b []byte) (int, error) {
	if p.stdout == nil {
		return 0, os.ErrInvalid
	}
	if len(b) == 0 {
		if p.isReadClosed() {
			return 0, os.ErrClosed
		}
		return p.stdout.Read(b)
	}

	if p.readTimer != nil {
		if err := p.readTimer.begin(); err != nil {
			return 0, p.ioError(err)
		}

		n, err := p.stdout.Read(b)
		return n, p.ioError(p.readTimer.end(err))
	}

	if !p.beginRead() {
		return 0, os.ErrClosed
	}

	n, err := p.stdout.Read(b)
	if p.endRead() {
		return 0, os.ErrClosed
	}
	return n, p.ioError(err)
}

// Write writes to the child stdin. Stdin must be enabled in Options.
// A deadline error aborts both media pipes.
func (p *Process) Write(b []byte) (int, error) {
	if p.stdin == nil {
		return 0, os.ErrInvalid
	}
	if len(b) == 0 {
		return p.stdin.Write(b)
	}

	if err := p.writeTimer.begin(); err != nil {
		return 0, p.ioError(err)
	}

	n, err := p.stdin.Write(b)
	return n, p.ioError(p.writeTimer.end(err))
}

// ioError treats a deadline as a terminal I/O failure rather than a
// retryable timeout. EOF and ordinary I/O errors do not trigger abort.
func (p *Process) ioError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		p.abort(err)
	}
	return err
}

// SetReadDeadline sets an absolute deadline for current and future reads.
// A zero time disables the deadline. It is not reset after a successful read.
// The deadline can be changed while Read
// is blocked, but once a read times out the media pipes are closed and
// termination is requested according to Options.
func (p *Process) SetReadDeadline(t time.Time) error {
	if p.stdout == nil {
		return os.ErrInvalid
	}
	if p.readTimer != nil {
		return p.readTimer.set(t)
	}
	p.drainMu.Lock()
	defer p.drainMu.Unlock()
	if p.readClosed {
		return os.ErrClosed
	}
	return p.stdout.SetReadDeadline(t)
}

// SetWriteDeadline is the write-side equivalent of SetReadDeadline.
func (p *Process) SetWriteDeadline(t time.Time) error {
	if p.stdin == nil {
		return os.ErrInvalid
	}
	if p.writeTimer != nil {
		return p.writeTimer.set(t)
	}
	return p.stdin.SetWriteDeadline(t)
}

// SetDeadline sets the same absolute deadline on all enabled media pipes.
// Both setters are attempted even if one fails. With neither pipe enabled,
// it returns os.ErrInvalid.
func (p *Process) SetDeadline(t time.Time) error {
	var err error
	if p.stdout != nil {
		err = p.SetReadDeadline(t)
	}
	if p.stdin != nil {
		err = errors.Join(err, p.SetWriteDeadline(t))
	}
	if p.stdout == nil && p.stdin == nil {
		return os.ErrInvalid
	}
	return err
}
