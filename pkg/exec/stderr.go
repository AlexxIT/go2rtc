package exec

import (
	"io"
	"sync"
)

const stderrSize = 4096

// tailBuffer keeps the last stderrSize bytes and optionally forwards output.
// String can take a snapshot while the process is running. Memory use is
// bounded regardless of how much diagnostic output the child produces.
type tailBuffer struct {
	mu     sync.Mutex
	buf    []byte
	output io.Writer
}

// Write always reports success to keep the os/exec stderr copier running,
// even if the optional diagnostic writer fails.
func (b *tailBuffer) Write(p []byte) (int, error) {
	b.append(p)

	// A logging failure must not stop os/exec from draining stderr. Do not
	// hold the buffer lock while calling an external writer.
	if b.output != nil {
		_, _ = b.output.Write(p)
	}
	return len(p), nil
}

func (b *tailBuffer) append(p []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	if n == 0 {
		return
	}

	// Allocate only when the child actually produces stderr.
	if b.buf == nil {
		b.buf = make([]byte, 0, stderrSize)
	}

	// Keep the end of large writes; otherwise discard only the old prefix.
	if n >= stderrSize {
		b.buf = append(b.buf[:0], p[n-stderrSize:]...)
	} else {
		if overflow := len(b.buf) + n - stderrSize; overflow > 0 {
			copy(b.buf, b.buf[overflow:])
			b.buf = b.buf[:len(b.buf)-overflow]
		}
		b.buf = append(b.buf, p...)
	}
}

// String returns an independent snapshot, not a view of the mutable buffer.
func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
