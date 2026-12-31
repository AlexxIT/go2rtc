package core

import (
	"errors"
	"net"
	"time"
)

// Accept waits for the next connection on ln. It fails only once ln is closed. Other errors,
// such as running out of file descriptors, pass: Accept reports them to onError, if set, and
// tries again after a pause that grows up to a second.
func Accept(ln net.Listener, onError func(error)) (net.Conn, error) {
	var pause time.Duration
	for {
		conn, err := ln.Accept()
		if err == nil || errors.Is(err, net.ErrClosed) {
			return conn, err
		}
		if onError != nil {
			onError(err)
		}
		pause = min(max(2*pause, 5*time.Millisecond), time.Second)
		time.Sleep(pause)
	}
}
