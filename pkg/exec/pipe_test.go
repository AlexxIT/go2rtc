package exec

import (
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

// Exercise native deadlines and the timer-based fallback.
func TestReadDeadline(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			t.Parallel()

			p := startHelper(t, "hold", Options{Stdout: true, KillSignal: os.Kill})
			if fallback {
				p.readTimer = &pipeTimer{p: p}
			}
			if err := p.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Read: %v", err)
			}
			if err := wait(t, p); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Wait: %v", err)
			}
		})
	}
}

// A write timeout must also unblock an active read on the other pipe.
func TestWriteDeadline(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			t.Parallel()

			p := startHelper(t, "hold", Options{Stdin: true, Stdout: true, KillSignal: os.Kill})
			if fallback {
				p.writeTimer = &pipeTimer{p: p}
			}
			read := make(chan error, 1)
			go func() {
				_, err := p.Read(make([]byte, 1))
				read <- err
			}()
			if err := p.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Write(make([]byte, 4<<20)); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Write: %v", err)
			}
			select {
			case err := <-read:
				if err == nil {
					t.Fatal("read returned no error")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("read blocked after write timeout")
			}
			if err := wait(t, p); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Wait: %v", err)
			}
		})
	}
}

// Deadlines persist across operations, but an expired idle deadline does
// not stop the child until the next I/O operation actually times out.
func TestIdleDeadline(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			t.Parallel()

			p := startHelper(t, "echo", Options{Stdin: true, Stdout: true, KillSignal: os.Kill})
			if fallback {
				p.readTimer = &pipeTimer{p: p}
			}
			if err := p.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 1)
			if _, err := io.ReadFull(p, b); err != nil || b[0] != 'x' {
				t.Fatalf("Read: %q, %v", b, err)
			}
			time.Sleep(300 * time.Millisecond)
			select {
			case <-p.Done():
				t.Fatal("idle deadline stopped process")
			default:
			}
			if _, err := p.Read(b); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Read: %v", err)
			}
			if err := wait(t, p); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Wait: %v", err)
			}
		})
	}
}

// Setting a deadline must also interrupt a read that was already blocked.
func TestChangeReadDeadline(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			t.Parallel()

			p := startHelper(t, "hold", Options{Stdout: true, KillSignal: os.Kill})
			if fallback {
				p.readTimer = &pipeTimer{p: p}
			}
			read := make(chan error, 1)
			go func() {
				_, err := p.Read(make([]byte, 1))
				read <- err
			}()
			time.Sleep(30 * time.Millisecond)
			if err := p.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-read:
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("Read: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("read blocked after deadline change")
			}
			if err := wait(t, p); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Wait: %v", err)
			}
		})
	}
}

// Clearing a deadline during a blocked read must cancel the old timer.
func TestClearReadDeadline(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			t.Parallel()

			p := startHelper(t, "echo", Options{Stdin: true, Stdout: true})
			if fallback {
				p.readTimer = &pipeTimer{p: p}
			}
			if err := p.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			read := make(chan error, 1)
			go func() {
				b := make([]byte, 1)
				_, err := io.ReadFull(p, b)
				if err == nil && b[0] != 'x' {
					err = fmt.Errorf("unexpected byte: %q", b)
				}
				read <- err
			}()
			time.Sleep(30 * time.Millisecond)
			if err := p.SetReadDeadline(time.Time{}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(250 * time.Millisecond)
			if _, err := p.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-read:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("read blocked after write")
			}
			_ = p.CloseStdin()
			if err := wait(t, p); err != nil {
				t.Fatal(err)
			}
		})
	}
}
