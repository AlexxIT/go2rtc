package xnet

import (
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// Accept waits for the next connection to ln. Unlike ln.Accept, it does not
// give up when accepting fails, for example because the process has run out of
// file descriptors: it passes the error to onError and tries again after a
// pause that grows from 5 ms to 1 s, as net/http does. It returns an error
// only when ln is closed.
func Accept(ln net.Listener, onError func(err error)) (net.Conn, error) {
	var delay time.Duration
	for {
		conn, err := ln.Accept()
		if err == nil || errors.Is(err, net.ErrClosed) {
			return conn, err
		}

		onError(err)

		delay = min(max(2*delay, 5*time.Millisecond), time.Second)
		time.Sleep(delay)
	}
}

// RequestBody combines an incoming HTTP request body with a response
// controller to expose read deadlines without bypassing HTTP body framing.
// It must only be used during the lifetime of the handler.
type RequestBody struct {
	io.ReadCloser
	*http.ResponseController
}

// NewRequestBody wraps the body of r with deadline support from w.
func NewRequestBody(w http.ResponseWriter, r *http.Request) *RequestBody {
	return &RequestBody{
		ReadCloser:         r.Body,
		ResponseController: http.NewResponseController(w),
	}
}
