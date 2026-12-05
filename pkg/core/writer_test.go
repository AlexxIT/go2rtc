package core

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

type testDeadlineWriter struct {
	deadlines []time.Time
	writes    int
	closed    bool
	err       error
}

func (w *testDeadlineWriter) Write(b []byte) (int, error) {
	w.writes++
	return len(b), nil
}

func (w *testDeadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return w.err
}

func (w *testDeadlineWriter) Close() error {
	w.closed = true
	return w.err
}

// A disabled timeout preserves the caller's absolute deadline. An enabled
// timeout renews it, and failure to set it must prevent the write.
func TestTimeoutWriter(t *testing.T) {
	src := &testDeadlineWriter{}
	w := NewTimeoutWriter(src, 0)
	deadline := time.Now().Add(time.Minute)
	if err := w.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	for _, timeout := range []time.Duration{0, -time.Second} {
		w.Timeout = timeout
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if len(src.deadlines) != 1 || !src.deadlines[0].Equal(deadline) {
		t.Fatal("write changed the absolute deadline")
	}

	w.Timeout = time.Second
	for i := 0; i < 2; i++ {
		before := time.Now().Add(w.Timeout)
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if len(src.deadlines) != i+2 || src.deadlines[i+1].Before(before) || src.deadlines[i+1].After(time.Now().Add(w.Timeout)) {
			t.Fatalf("unexpected deadlines: %v", src.deadlines)
		}
	}

	src.err = errors.New("deadline failure")
	if n, err := w.Write([]byte("x")); n != 0 || !errors.Is(err, src.err) || src.writes != 4 {
		t.Fatalf("write after deadline failure: %d, %v, writes=%d", n, err, src.writes)
	}
	if err := w.Close(); !errors.Is(err, src.err) || !src.closed {
		t.Fatalf("close not forwarded: %v", err)
	}
}

func TestTimeoutWriterBlockedWrite(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	w := NewTimeoutWriter(local, 20*time.Millisecond)
	defer w.Close()

	if _, err := w.Write([]byte("x")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected write result: %v", err)
	}
}
