package exec

import (
	"os"
	"os/exec"
	"time"
)

// waitChild supervises only the direct child on non-Linux platforms.
// A nil signal skips initial delivery; a positive grace period schedules
// a forced kill after stop closes, independently of the initial signal.
// Cmd.WaitDelay is reserved for stderr cleanup.
func waitChild(cmd *exec.Cmd, stop <-chan struct{}, sig os.Signal, grace time.Duration) error {
	// Wait runs exactly once. Its buffered result can be collected either
	// on natural exit or after a termination request.
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		return err
	case <-stop:
	}

	if sig != nil {
		if err := cmd.Process.Signal(sig); err != nil {
			// Windows, for example, does not support Unix soft signals.
			// Fall back to Kill even when timed escalation is disabled.
			_ = cmd.Process.Kill()
			return <-exited
		}
	}

	// No timer is needed after a forced kill or when escalation is disabled.
	if sig == os.Kill || grace <= 0 {
		return <-exited
	}

	// Unlike Linux group supervision, we can return as soon as the direct
	// child exits: there are no descendants to signal later.
	timer := time.NewTimer(grace)
	defer timer.Stop()

	select {
	case err := <-exited:
		return err
	case <-timer.C:
		_ = cmd.Process.Kill()
		return <-exited
	}
}
