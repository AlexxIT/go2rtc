package exec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// Reuse the test executable as a portable subprocess with controlled I/O
// and exit behavior, avoiding dependencies on shell commands.
func TestHelperProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "exit":
		_, _ = io.WriteString(os.Stdout, "last frame")
		_, _ = io.WriteString(os.Stderr, strings.Repeat("x", 64<<10)+"last error")
		os.Exit(7)
	case "echo":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "close":
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = io.WriteString(os.Stderr, "closed stdin")
	case "hold":
		for {
			time.Sleep(time.Hour)
		}
	default:
		os.Exit(99)
	}
	os.Exit(0)
}

func startHelper(t *testing.T, mode string, opt Options) *Process {
	t.Helper()
	p, err := Start([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--", mode}, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Close()
		select {
		case <-p.Done():
		case <-time.After(5 * time.Second):
			t.Error("process did not stop")
		}
	})
	return p
}

func wait(t *testing.T, p *Process) error {
	t.Helper()
	select {
	case <-p.Done():
		return p.Wait()
	case <-time.After(10 * time.Second):
		t.Fatal("process did not exit")
		return nil
	}
}

func TestStartError(t *testing.T) {
	for _, args := range [][]string{nil, {""}, {"go2rtc-exec-does-not-exist"}} {
		if p, err := Start(args, Options{Stdin: true, Stdout: true}); p != nil || err == nil {
			t.Fatalf("Start(%v) = %v, %v", args, p, err)
		}
	}
}

// Wait must preserve the caller-owned stdout and the final stderr tail.
func TestExitPreservesStdoutAndStderr(t *testing.T) {
	p := startHelper(t, "exit", Options{Stdout: true})
	var exit *exec.ExitError
	if err := wait(t, p); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("Wait: %v", err)
	}
	b, err := io.ReadAll(p)
	if err != nil || string(b) != "last frame" {
		t.Fatalf("stdout = %q, %v", b, err)
	}
	if s := p.Stderr(); len(s) != stderrSize || !strings.HasSuffix(s, "last error") {
		t.Fatalf("stderr = %d bytes, suffix=%t", len(s), strings.HasSuffix(s, "last error"))
	}
	_ = p.Close()
	if p.Wait() != exit {
		t.Fatal("Close changed exit status")
	}
}

// Drain stdout while writing stdin to avoid deadlocking on full pipes.
func TestDuplex(t *testing.T) {
	t.Parallel()

	p := startHelper(t, "echo", Options{Stdin: true, Stdout: true})
	want := bytes.Repeat([]byte("frame"), 1<<16)
	written := make(chan error, 1)
	go func() {
		n, err := p.Write(want)
		if err == nil && n != len(want) {
			err = io.ErrShortWrite
		}
		if closeErr := p.CloseStdin(); err == nil {
			err = closeErr
		}
		written <- err
	}()
	got, err := io.ReadAll(p)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("stdout = %d bytes, %v", len(got), err)
	}
	if err = <-written; err != nil {
		t.Fatal(err)
	}
	if err = wait(t, p); err != nil {
		t.Fatal(err)
	}
}

// Concurrent cleanup must unblock an active read and publish one result
// to every Wait caller.
func TestConcurrentCloseAndWait(t *testing.T) {
	t.Parallel()

	p := startHelper(t, "hold", Options{Stdout: true, KillSignal: os.Kill})
	read := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]byte, 1))
		read <- err
	}()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _ = p.Close() }()
		go func() { defer wg.Done(); _ = p.Wait(); _ = p.Stderr() }()
	}
	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("read returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked after Close")
	}
}

func TestTailBuffer(t *testing.T) {
	var b tailBuffer
	var want string
	for i := 0; i < 100; i++ {
		s := strings.Repeat(fmt.Sprint(i), i*3)
		_, _ = b.Write([]byte(s))
		want += s
		if len(want) > stderrSize {
			want = want[len(want)-stderrSize:]
		}
		if b.String() != want {
			t.Fatal("wrong stderr tail")
		}
	}
}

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

func TestStderrWriter(t *testing.T) {
	var output bytes.Buffer
	p := startHelper(t, "exit", Options{Stderr: &output})
	var exit *exec.ExitError
	if err := wait(t, p); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("Wait: %v", err)
	}
	want := strings.Repeat("x", 64<<10) + "last error"
	if output.String() != want || p.Stderr() != want[len(want)-stderrSize:] {
		t.Fatal("stderr was not captured and forwarded")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestStderrWriterError(t *testing.T) {
	p := startHelper(t, "exit", Options{Stderr: failingWriter{}})
	var exit *exec.ExitError
	if err := wait(t, p); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("Wait: %v", err)
	}
	if !strings.HasSuffix(p.Stderr(), "last error") {
		t.Fatal("logging failure interrupted stderr capture")
	}
}

// The zero termination options leave the child to exit on its own.
func TestCloseWithoutSignal(t *testing.T) {
	for _, timeout := range []time.Duration{0, -1} {
		t.Run(timeout.String(), func(t *testing.T) {
			p := startHelper(t, "close", Options{Stdin: true, KillTimeout: timeout})
			_ = p.Close()
			if err := wait(t, p); err != nil {
				t.Fatal(err)
			}
			if p.Stderr() != "closed stdin" {
				t.Fatalf("child did not exit naturally: %q", p.Stderr())
			}
		})
	}
}

// A positive grace period enables a forced kill without an initial signal.
func TestDelayedKillWithoutSignal(t *testing.T) {
	t.Parallel()

	const grace = 200 * time.Millisecond
	p := startHelper(t, "hold", Options{KillTimeout: grace})
	started := time.Now()
	_ = p.Close()
	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) < grace {
		t.Fatal("process killed before grace period expired")
	}
}
