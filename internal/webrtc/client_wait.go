package webrtc

import (
	"errors"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// connectTimeout limits how long a client dial waits for its peer
// connection. A peer that keeps its signaling channel open and never
// answers, as an offline camera can, otherwise holds the dial open.
var connectTimeout = 20 * time.Second

var errConnectTimeout = errors.New("webrtc: no connection before the timeout")

// waitConnected waits for connState until the deadline. On a timeout the
// caller must close its PC and signaling connection, which ends the wait
// goroutine.
func waitConnected(connState *core.Waiter, deadline time.Time) error {
	waitErr := make(chan error, 1)
	go func() { waitErr <- connState.Wait() }()

	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()

	select {
	case err := <-waitErr:
		return err
	case <-timer.C:
		return errConnectTimeout
	}
}
