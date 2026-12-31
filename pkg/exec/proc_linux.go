package exec

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// configureProcess creates a private process group so that signals can
// reach both the child and descendants that have not left the group.
// Pdeathsig requests termination when the creating OS thread dies.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM, Setpgid: true}
}

// waitProcess supervises the process group until the child exits or stop
// is closed. A nil signal skips initial delivery; a non-positive grace
// period disables timed escalation, not automatic group cleanup on exit.
func waitProcess(cmd *exec.Cmd, stop <-chan struct{}, sig os.Signal, grace time.Duration) error {
	// WNOWAIT reports the exit without reaping the child. The PID remains
	// reserved until Cmd.Wait, so we can safely signal the process group.
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() {
		var info unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
			if err != unix.EINTR {
				exited <- err
				return
			}
		}
	}()

	// Keep the group leader unreaped until all group signals have been sent.
	// No delayed signal can hit an unrelated group after PID reuse.
	select {
	case err := <-exited:
		if err != nil {
			return failWait(cmd, err)
		}
		// The leader exited naturally, but descendants may still be
		// running and holding inherited pipes open.
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	case <-stop:
		// A nil signal becomes zero, meaning no initial signal.
		// Unsupported signal types fall back to SIGKILL.
		s, ok := sig.(syscall.Signal)
		if !ok && sig != nil {
			s = syscall.SIGKILL
		}

		// Signal zero only checks for existence. Handle SIGKILL separately
		// to ensure the direct child is also signaled if it left the group.
		if s != 0 && s != syscall.SIGKILL && syscall.Kill(-pid, s) != nil {
			// Try the direct child before falling back to SIGKILL.
			if err := cmd.Process.Signal(s); err != nil {
				s = syscall.SIGKILL
			}
		}

		if s == syscall.SIGKILL {
			// The initial signal may have failed. Kill the group as well as
			// the direct child before releasing the leader PID.
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		} else if grace > 0 {
			// Descendants may still be alive after the leader exits. Keep
			// its PID reserved for the full grace period, but stop using
			// group signals if WNOWAIT fails while we are waiting.
			timer := time.NewTimer(grace)
			defer timer.Stop()

			select {
			case err := <-exited:
				if err != nil {
					return failWait(cmd, err)
				}
				if hasGroupDescendants(pid) {
					// Keep the leader PID reserved until the grace period expires.
					<-timer.C
				}
				// Always kill the group before reaping the leader so a descendant
				// missed by the /proc scan (e.g. forked during the scan) cannot
				// survive Close.
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = cmd.Process.Kill()
				return cmd.Wait()
			case <-timer.C:
				// The leader has not yet been observed exiting. Kill both targets.
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = cmd.Process.Kill()
			}
		}

		// Without escalation, this may block indefinitely if the child
		// does not exit in response to the initial signal or closed pipes.
		if err := <-exited; err != nil {
			return failWait(cmd, err)
		}
	}

	// All group signals have been sent. Reap the child and let os/exec
	// finish draining stderr.
	return cmd.Wait()
}

// failWait terminates the direct child if WNOWAIT fails. Without a confirmed
// unreaped leader, it is not safe to send further signals to the group.
func failWait(cmd *exec.Cmd, err error) error {
	killErr := cmd.Process.Kill()
	if errors.Is(killErr, os.ErrProcessDone) {
		killErr = nil
	}

	// The exit status after a forced kill is not useful here.
	_ = cmd.Wait()
	return errors.Join(os.NewSyscallError("waitid", err), killErr)
}

// hasGroupDescendants reports whether any process other than pgid still has
// live threads in the process group. On /proc read errors, it returns true so
// the caller conservatively waits out the grace period.
func hasGroupDescendants(pgid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true
	}
	want := strconv.Itoa(pgid)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == want {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return true
		}
		if statHasLiveGroupMember(data, want) {
			return true
		}
	}
	return false
}

// statHasLiveGroupMember parses a /proc/<pid>/stat line for process group want.
// A zombie thread-group leader with num_threads > 1 still has live threads.
func statHasLiveGroupMember(data []byte, want string) bool {
	i := bytes.LastIndexByte(data, ')')
	if i < 0 || i+2 >= len(data) {
		return false
	}
	fields := strings.Fields(string(data[i+2:]))
	if len(fields) < 3 || fields[2] != want {
		return false
	}
	if fields[0] == "Z" {
		// Truncated stat lines cannot prove the zombie has no live threads.
		return len(fields) < 18 || fields[17] != "1"
	}
	return true
}
