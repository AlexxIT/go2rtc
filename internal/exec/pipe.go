package exec

import "github.com/AlexxIT/go2rtc/pkg/exec"

// Closing stdin must not close the process or discard unread stdout.
type pipeInput struct {
	*exec.Process
}

func (p pipeInput) Close() error {
	return p.CloseStdin()
}
