package core

import (
	"io"
	"time"
)

// DeadlineWriter is a writable transport with deadline support.
type DeadlineWriter interface {
	io.WriteCloser
	SetWriteDeadline(time.Time) error
}

// TimeoutWriter refreshes the write deadline before each write operation.
// Close and SetWriteDeadline are forwarded to the underlying transport.
type TimeoutWriter struct {
	DeadlineWriter

	// A non-positive Timeout disables automatic deadline updates, allowing
	// the caller to manage absolute deadlines manually. It must not be changed
	// concurrently with Write.
	Timeout time.Duration
}

func NewTimeoutWriter(wr DeadlineWriter, timeout time.Duration) *TimeoutWriter {
	return &TimeoutWriter{
		DeadlineWriter: wr,
		Timeout:        timeout,
	}
}

func (w *TimeoutWriter) Write(b []byte) (int, error) {
	if w.Timeout > 0 {
		if err := w.SetWriteDeadline(time.Now().Add(w.Timeout)); err != nil {
			return 0, err
		}
	}
	return w.DeadlineWriter.Write(b)
}
