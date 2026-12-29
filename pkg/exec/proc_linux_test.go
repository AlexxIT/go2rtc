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

func TestLinuxFastExitWithoutDescendants(t *testing.T) {
	t.Parallel()

	p, err := Start([]string{"sh", "-c", "trap 'exit 0' INT; echo ready; read _"}, Options{
		Stdin: true, Stdout: true, KillSignal: syscall.SIGINT, KillTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	_ = p.stdout.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err = bufio.NewReader(p).ReadString('\n'); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	_ = p.Close()
	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= 2*time.Second {
		t.Fatalf("waited %v despite no surviving descendants", elapsed)
	}
}

func TestStatHasLiveGroupMember(t *testing.T) {
	t.Parallel()

	// Build /proc/<pid>/stat tails with 18+ fields after "(comm) ".
	stat := func(comm, state, pgrp, threads string) []byte {
		// Fields after "(comm) ": state ppid pgrp session tty tpgid flags minflt cminflt majflt cmajflt utime stime cutime cstime prio nice num_threads
		return []byte(fmt.Sprintf("42 (%s) %s 1 %s 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 %s", comm, state, pgrp, threads))
	}

	tests := []struct {
		name string
		data []byte
		want bool
	}{
		{"running descendant", stat("child", "S", "100", "1"), true},
		{"comm with parens and spaces", stat("my (child) 1", "R", "100", "1"), true},
		{"unrelated pgrp", stat("other", "S", "200", "1"), false},
		{"dead zombie single thread", stat("gone", "Z", "100", "1"), false},
		{"zombie leader with live threads", stat("thr", "Z", "100", "2"), true},
		{"truncated zombie stat", []byte("42 (trunc) Z 1 100"), true},
		{"malformed stat without paren", []byte("42 bad line"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := statHasLiveGroupMember(tt.data, "100"); got != tt.want {
				t.Fatalf("statHasLiveGroupMember(%q) = %v, want %v", tt.data, got, tt.want)
			}
		})
	}
}

func TestLinuxGraceWithLiveDescendant(t *testing.T) {
	t.Parallel()

	const grace = 120 * time.Millisecond
	// Leader exits immediately on TERM while the descendant ignores TERM.
	p, err := Start([]string{"sh", "-c", "trap 'exit 0' TERM; (trap '' TERM; sleep 60) & echo $!; wait"}, Options{
		Stdout: true, KillSignal: syscall.SIGTERM, KillTimeout: grace,
	})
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
	_ = p.Close()
	if err := wait(t, p); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < grace {
		t.Fatalf("killed descendant after %v, before %v grace period", elapsed, grace)
	}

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
}
