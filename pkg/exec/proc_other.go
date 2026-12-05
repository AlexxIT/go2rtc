//go:build !linux

package exec

import (
	"os"
	"os/exec"
	"time"
)

// Non-Linux platforms use the standard process attributes. No process
// group or Windows job object is created, so descendants are not managed.
func configureProcess(_ *exec.Cmd) {}

// waitProcess delegates to the direct-child supervisor on these platforms.
func waitProcess(cmd *exec.Cmd, stop <-chan struct{}, sig os.Signal, grace time.Duration) error {
	return waitChild(cmd, stop, sig, grace)
}
