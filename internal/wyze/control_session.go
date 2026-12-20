package wyze

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/wyze"
)

// controlConn is a commands-only camera session.
type controlConn interface {
	controller
	Stop() error
}

// dialControl opens a commands-only session; tests replace it.
var dialControl = func(rawURL string) (controlConn, error) {
	return wyze.DialControl(rawURL)
}

// controlSession is a wake=control session for one stream. ready closes when
// the dial ends; conn and err are set before that.
type controlSession struct {
	ready chan struct{}
	conn  controlConn
	err   error
	refs  int
	timer *time.Timer
}

var (
	controlMu       sync.Mutex
	controlSessions = map[string]*controlSession{}
)

// openControl gives the handler a camera session for src with no video: the
// live producer when there is one, else a commands-only session dialed from
// the stream's wyze:// source. The returned func closes the session after
// wakeLinger; calls inside that window reuse it.
func openControl(src string) (func(), error) {
	stream := streams.Get(src)
	if stream == nil {
		return nil, fmt.Errorf("wyze camera stream %q not found", src)
	}
	if liveController(stream) != nil {
		return func() {}, nil
	}
	rawURL := wyzeSource(stream)
	if rawURL == "" {
		return nil, fmt.Errorf("stream %q has no wyze camera source", src)
	}

	controlMu.Lock()
	s := controlSessions[src]
	if s == nil {
		s = &controlSession{ready: make(chan struct{})}
		controlSessions[src] = s
		go func() {
			s.conn, s.err = dialControl(rawURL)
			close(s.ready)
		}()
	}
	s.refs++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	controlMu.Unlock()

	<-s.ready
	if s.err != nil {
		controlMu.Lock()
		s.refs--
		if controlSessions[src] == s {
			delete(controlSessions, src)
		}
		controlMu.Unlock()
		return nil, fmt.Errorf("wyze camera %q control: %w", src, s.err)
	}
	return func() { releaseControl(src, s) }, nil
}

func releaseControl(src string, s *controlSession) {
	controlMu.Lock()
	defer controlMu.Unlock()
	if s.refs--; s.refs > 0 {
		return
	}
	s.timer = time.AfterFunc(wakeLinger, func() {
		controlMu.Lock()
		defer controlMu.Unlock()
		if s.refs > 0 || controlSessions[src] != s {
			return
		}
		delete(controlSessions, src)
		_ = s.conn.Stop()
	})
}

// sessionController is the ready commands-only session for src, or nil.
func sessionController(src string) controller {
	controlMu.Lock()
	s := controlSessions[src]
	controlMu.Unlock()
	if s == nil {
		return nil
	}
	select {
	case <-s.ready:
		if s.err == nil {
			return s.conn
		}
	default:
	}
	return nil
}

func liveController(stream *streams.Stream) controller {
	for _, p := range stream.Producers() {
		if c, ok := p.(controller); ok {
			return c
		}
	}
	return nil
}

func wyzeSource(stream *streams.Stream) string {
	for _, s := range stream.Sources() {
		if strings.HasPrefix(s, "wyze://") {
			return s
		}
	}
	return ""
}
