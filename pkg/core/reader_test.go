package core

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

type testDeadlineReader struct {
	*strings.Reader
	deadlines []time.Time
	reads     int
	closed    bool
	err       error
}

func (r *testDeadlineReader) Read(b []byte) (int, error) {
	r.reads++
	return r.Reader.Read(b)
}

func (r *testDeadlineReader) SetReadDeadline(deadline time.Time) error {
	r.deadlines = append(r.deadlines, deadline)
	return r.err
}

func (r *testDeadlineReader) Close() error {
	r.closed = true
	return r.err
}

func TestTimeoutReader(t *testing.T) {
	src := &testDeadlineReader{Reader: strings.NewReader("abc")}
	r := NewTimeoutReader(src, 0)
	deadline := time.Now().Add(time.Minute)
	if err := r.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	for _, timeout := range []time.Duration{0, -time.Second} {
		r.Timeout = timeout
		if _, err := r.Read(b); err != nil {
			t.Fatal(err)
		}
	}
	if len(src.deadlines) != 1 || !src.deadlines[0].Equal(deadline) {
		t.Fatal("read changed the absolute deadline")
	}

	r.Timeout = time.Second
	before := time.Now().Add(r.Timeout)
	if _, err := r.Read(b); err != nil {
		t.Fatal(err)
	}
	if len(src.deadlines) != 2 || src.deadlines[1].Before(before) || src.deadlines[1].After(time.Now().Add(r.Timeout)) {
		t.Fatalf("unexpected deadlines: %v", src.deadlines)
	}

	src.err = errors.New("deadline failure")
	if n, err := r.Read(b); n != 0 || !errors.Is(err, src.err) || src.reads != 3 {
		t.Fatalf("read after deadline failure: %d, %v, reads=%d", n, err, src.reads)
	}
	if err := r.Close(); !errors.Is(err, src.err) || !src.closed {
		t.Fatalf("close not forwarded: %v", err)
	}
}

func TestBufferedTimeoutReader(t *testing.T) {
	src := &testDeadlineReader{Reader: strings.NewReader(strings.Repeat("x", 64))}
	r := NewTimeoutReaderSize(src, time.Second, 16)
	b := make([]byte, 1)
	for i := 0; i < 17; i++ {
		if n, err := r.Read(b); n != 1 || err != nil {
			t.Fatalf("read %d: %d, %v", i, n, err)
		}
		want := i/16 + 1
		if src.reads != want || len(src.deadlines) != want {
			t.Fatalf("read %d: reads=%d, deadlines=%d, want=%d", i, src.reads, len(src.deadlines), want)
		}
	}
	if err := r.SetReadDeadline(time.Time{}); err != nil || !src.deadlines[2].IsZero() {
		t.Fatalf("deadline reset not forwarded: %v", err)
	}
	if err := r.Close(); err != nil || !src.closed {
		t.Fatalf("close not forwarded: %v", err)
	}
}

func TestTimeoutReaderBlockedRead(t *testing.T) {
	for _, size := range []int{0, 64} {
		local, remote := net.Pipe()
		var r DeadlineReader = NewTimeoutReader(local, 20*time.Millisecond)
		if size > 0 {
			r = NewTimeoutReaderSize(local, 20*time.Millisecond, size)
		}
		_, err := r.Read(make([]byte, 1))
		_ = r.Close()
		_ = remote.Close()
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("size %d: %v", size, err)
		}
	}
}

func TestNewBufferedReader(t *testing.T) {
	rd := bufio.NewReader(strings.NewReader("abc"))
	if got := NewBufferedReader(rd); got != rd {
		t.Fatal("existing bufio.Reader was not reused")
	}
	if got := NewBufferedReader(strings.NewReader("abc")); got.Size() != 4096 {
		t.Fatalf("default buffer size = %d", got.Size())
	}

	for _, size := range []int{4096, 64 << 10} {
		src := &testDeadlineReader{Reader: strings.NewReader(strings.Repeat("x", size) + "y")}
		r := NewTimeoutReaderSize(src, 0, size)
		if _, err := r.Peek(4); err != nil {
			t.Fatal(err)
		}
		rd := NewBufferedReaderSize(r, size)
		if rd != r.Reader || NewBufferedReader(r) != rd {
			t.Fatal("existing BufferedTimeoutReader buffer was not reused")
		}
		if rd.Buffered() != size || src.reads != 1 || len(src.deadlines) != 0 {
			t.Fatal("buffered data or absolute deadline was changed")
		}
		// As in exec, enable rolling deadlines only after probing.
		r.Timeout = time.Second
		if _, err := rd.Discard(size - 1); err != nil {
			t.Fatal(err)
		}
		if b, err := rd.ReadByte(); err != nil || b != 'x' || src.reads != 1 || len(src.deadlines) != 0 {
			t.Fatalf("buffered read: %q, %v", b, err)
		}
		if b, err := rd.ReadByte(); err != nil || b != 'y' || src.reads != 2 || len(src.deadlines) != 1 {
			t.Fatalf("transport read: %q, %v", b, err)
		}
		if err := r.Close(); err != nil || !src.closed {
			t.Fatalf("close not forwarded: %v", err)
		}
	}
}

func TestNewBufferedReaderSizeLarger(t *testing.T) {
	src := &testDeadlineReader{Reader: strings.NewReader("abcdefghijklmnopqrstuvwxyz")}
	r := NewTimeoutReaderSize(src, time.Second, 16)
	if _, err := r.Peek(4); err != nil {
		t.Fatal(err)
	}
	rd := NewBufferedReaderSize(r, 4096)
	if rd.Size() != 4096 {
		t.Fatalf("buffer size = %d", rd.Size())
	}
	b, err := io.ReadAll(rd)
	if err != nil || string(b) != "abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("read = %q, %v", b, err)
	}
	if len(src.deadlines) == 0 || len(src.deadlines) != src.reads {
		t.Fatal("read deadlines were not preserved")
	}
}
