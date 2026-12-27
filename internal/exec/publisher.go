package exec

import (
	"errors"
	"os"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
)

// waitPublisher waits for the server to hand over the negotiated producer.
// An early child exit must also end the wait, even without a startup timeout.
func waitPublisher(process *exec.Process, ready <-chan core.Producer, deadline time.Time) (core.Producer, error) {
	// A nil channel disables only the timeout case, not process exit detection.
	var expired <-chan time.Time
	if !deadline.IsZero() {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		expired = timer.C
	}

	select {
	case <-expired:
		return nil, os.ErrDeadlineExceeded
	case <-process.Done():
		// The startup error handler adds the final process exit status.
		return nil, errors.New("process exited before publisher connection")
	case prod, ok := <-ready:
		// Receiving the producer transfers ownership from the reservation.
		if !ok || prod == nil {
			return nil, errors.New("publisher closed before connection")
		}
		return prod, nil
	}
}
