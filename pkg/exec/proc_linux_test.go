package exec

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Verify that supervised exits clean up descendants, including when the
// initial signal is ignored, absent or invalid.
func TestLinuxGroupCleanup(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		signal  os.Signal
		natural bool
		grace   time.Duration
	}{
		{"stop", syscall.SIGTERM, false, 100 * time.Millisecond},
		{"delayed", nil, false, 100 * time.Millisecond},
		{"kill", syscall.SIGKILL, false, 0},
		{"exit", syscall.SIGTERM, true, 100 * time.Millisecond},
		{"invalid", syscall.Signal(999), false, 100 * time.Millisecond},
		{"zero", syscall.Signal(0), false, 100 * time.Millisecond},
	} {
		script := "trap '' TERM; sleep 60 & echo $!; wait"
		if test.natural {
			script = "sleep 60 & echo $!; exit 0"
		}
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			p, err := Start([]string{"sh", "-c", script}, Options{Stdout: true, KillSignal: test.signal, KillTimeout: test.grace})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			_ = p.stdout.SetReadDeadline(time.Now().Add(5 * time.Second))
			line, err := bufio.NewReader(p).ReadString('\n')
			var pid int
			if _, scanErr := fmt.Sscan(line, &pid); err != nil || scanErr != nil || pid <= 0 {
				t.Fatalf("ready = %q, %v", line, err)
			}
			started := time.Now()
			if !test.natural {
				_ = p.Close()
			}
			if err := wait(t, p); err != nil {
				t.Fatal(err)
			}
			if !test.natural && test.signal != syscall.SIGKILL && test.signal != syscall.Signal(999) && time.Since(started) < test.grace {
				t.Fatal("process killed before grace period expired")
			}

			// A killed orphan can briefly remain as a zombie until PID 1
			// reaps it. Verify the descendant is no longer running.
			deadline := time.Now().Add(2 * time.Second)
			for {
				stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
				if os.IsNotExist(err) || (err == nil && strings.Contains(string(stat), ") Z ")) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("descendant %d still running: %s (%v)", pid, stat, err)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if test.natural {
				_, err := p.Read(make([]byte, 1))
				if err == nil || os.IsTimeout(err) {
					t.Fatalf("stdout still open: %v", err)
				}
			}
		})
	}
}

func TestLinuxNoEscalation(t *testing.T) {
	t.Parallel()

	// Exit on the soft signal without escalation.
	p, err := Start([]string{"sh", "-c", "trap 'echo stopped >&2; exit 0' TERM; echo ready; while :; do sleep 1; done"}, Options{
		Stdout: true, KillSignal: syscall.SIGTERM, KillTimeout: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	_ = p.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err = bufio.NewReader(p).ReadString('\n'); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	_ = p.Close()
	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) >= 5*time.Second || !strings.Contains(p.Stderr(), "stopped") {
		t.Fatalf("expected soft termination without escalation, stderr: %q", p.Stderr())
	}
}

func TestLinuxWaitFailure(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "hold")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()

	// Exercise the failure path without changing process-wide wait behavior.
	if err := failWait(cmd, syscall.ENOSYS); !errors.Is(err, syscall.ENOSYS) {
		t.Fatalf("supervision error: %v", err)
	}
	if cmd.ProcessState == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected killed and reaped child, got %v", cmd.ProcessState)
	}
}

// With termination disabled, a natural exit must not kill descendants.
// The test cleans up the surviving descendant explicitly.
func TestLinuxExitWithoutGroupCleanup(t *testing.T) {
	p, err := Start([]string{"sh", "-c", "sleep 60 </dev/null >/dev/null 2>&1 & echo $!"}, Options{Stdout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	_ = p.stdout.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(p).ReadString('\n')
	var pid int
	if _, scanErr := fmt.Sscan(line, &pid); err != nil || scanErr != nil || pid <= 0 {
		t.Fatalf("ready = %q, %v", line, err)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)

	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil || strings.Contains(string(stat), ") Z ") {
		t.Fatalf("descendant %d was stopped: %s (%v)", pid, stat, err)
	}
}

func TestLinuxSoftStopDrainsStdout(t *testing.T) {
	t.Parallel()

	t.Run("blocked-read", func(t *testing.T) {
		t.Parallel()

		p := startHelper(t, "soft-wait", Options{
			Stdout: true, KillSignal: syscall.SIGINT, KillTimeout: 5 * time.Second,
		})
		_ = p.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := bufio.NewReader(p).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		_ = p.SetReadDeadline(time.Time{})

		readErr := make(chan error, 1)
		go func() {
			_, err := p.Read(make([]byte, 16))
			readErr <- err
		}()
		time.Sleep(30 * time.Millisecond)

		started := time.Now()
		_ = p.Close()
		if elapsed := time.Since(started); elapsed >= 50*time.Millisecond {
			t.Fatalf("Close blocked for %v", elapsed)
		}

		select {
		case err := <-readErr:
			if !errors.Is(err, os.ErrClosed) {
				t.Fatalf("Read error = %v, want os.ErrClosed", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Read stayed blocked after Close")
		}

		if err := wait(t, p); err != nil {
			t.Fatalf("Wait: %v (stderr=%q)", err, p.Stderr())
		}
		if !strings.Contains(p.Stderr(), "cleaned") {
			t.Fatalf("child did not finish cleanup: stderr=%q", p.Stderr())
		}
		if _, err := p.stdout.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("stdout still open after Wait: %v", err)
		}
	})

	t.Run("continuous-writer", func(t *testing.T) {
		t.Parallel()

		p := startHelper(t, "soft-stream", Options{
			Stdout: true, KillSignal: syscall.SIGINT, KillTimeout: 5 * time.Second,
		})
		buf := make([]byte, 64)
		if _, err := p.Read(buf); err != nil {
			t.Fatal(err)
		}

		_ = p.Close()
		if err := wait(t, p); err != nil {
			t.Fatalf("Wait: %v (stderr=%q)", err, p.Stderr())
		}
		if !strings.Contains(p.Stderr(), "cleaned") {
			t.Fatalf("child did not finish cleanup: stderr=%q", p.Stderr())
		}
		if _, err := p.stdout.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("stdout still open after Wait: %v", err)
		}
	})

	t.Run("descendant-holds-stdout", func(t *testing.T) {
		t.Parallel()

		p, err := Start([]string{"sh", "-c", "trap 'exit 0' TERM; sleep 60 & echo ready; wait"}, Options{
			Stdout: true, KillSignal: syscall.SIGTERM, KillTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()

		_ = p.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := bufio.NewReader(p).ReadString('\n'); err != nil {
			t.Fatal(err)
		}

		_ = p.Close()
		if err := wait(t, p); err != nil {
			t.Fatal(err)
		}
		if _, err := p.stdout.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("stdout still open after Wait: %v", err)
		}
	})

	t.Run("immediate-close-when-not-soft", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name     string
			sig      os.Signal
			fallback bool
		}{
			{"nil-signal", nil, false},
			{"sigkill", os.Kill, false},
			{"fallback-timer", syscall.SIGTERM, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p := startHelper(t, "hold", Options{
					Stdout: true, KillSignal: tc.sig, KillTimeout: 2 * time.Second,
				})
				if tc.fallback {
					p.readTimer = &pipeTimer{p: p}
				}
				_ = p.Close()
				if _, err := p.stdout.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
					t.Fatalf("stdout not closed immediately on Close: %v", err)
				}
			})
		}
	})
}
