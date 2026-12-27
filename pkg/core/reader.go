package core

import (
	"bufio"
	"io"
	"time"
)

// DeadlineReader is a readable transport with deadline support.
type DeadlineReader interface {
	io.ReadCloser
	SetReadDeadline(time.Time) error
}

// PeekReader supports inspecting and discarding buffered data.
type PeekReader interface {
	io.Reader
	Peek(n int) ([]byte, error)
	Discard(n int) (int, error)
}

// TimeoutReader refreshes the read deadline before each read operation.
// Close and SetReadDeadline are forwarded to the underlying transport.
type TimeoutReader struct {
	DeadlineReader

	// Timeout is the maximum duration of a single read operation.
	// A non-positive value disables automatic deadline updates,
	// allowing the caller to manage absolute deadlines manually.
	// It must not be changed concurrently with Read.
	Timeout time.Duration
}

func NewTimeoutReader(rd DeadlineReader, timeout time.Duration) *TimeoutReader {
	return &TimeoutReader{
		DeadlineReader: rd,
		Timeout:        timeout,
	}
}

func (r *TimeoutReader) Read(b []byte) (int, error) {
	if r.Timeout > 0 {
		if err := r.SetReadDeadline(time.Now().Add(r.Timeout)); err != nil {
			return 0, err
		}
	}
	return r.DeadlineReader.Read(b)
}

// BufferedTimeoutReader provides buffered access to a TimeoutReader.
// Deadlines are refreshed only when reading from the underlying transport,
// not when reading already buffered data.
//
// The embedded bufio.Reader exposes Peek, Discard and other buffered
// operations. Reset must not be used to replace the underlying reader,
// as this would bypass automatic deadline updates.
type BufferedTimeoutReader struct {
	*TimeoutReader
	*bufio.Reader
}

func NewTimeoutReaderSize(rd DeadlineReader, timeout time.Duration, size int) *BufferedTimeoutReader {
	r := NewTimeoutReader(rd, timeout)
	return &BufferedTimeoutReader{
		TimeoutReader: r,
		Reader:        bufio.NewReaderSize(r, size),
	}
}

func (r *BufferedTimeoutReader) Read(b []byte) (int, error) {
	return r.Reader.Read(b)
}

// NewBufferedReader is like bufio.NewReader but also reuses the buffer
// of a BufferedTimeoutReader. The caller retains the original transport
// for closing and setting deadlines.
func NewBufferedReader(r io.Reader) *bufio.Reader {
	return NewBufferedReaderSize(r, 4096)
}

// NewBufferedReaderSize is like bufio.NewReaderSize but also recognizes
// BufferedTimeoutReader, preserving its buffered data and read timeouts.
func NewBufferedReaderSize(r io.Reader, size int) *bufio.Reader {
	if rd, ok := r.(*BufferedTimeoutReader); ok {
		r = rd.Reader
	}
	return bufio.NewReaderSize(r, size)
}
