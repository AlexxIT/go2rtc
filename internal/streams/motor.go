package streams

import (
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/probe"
)

// Motorer is a source that can move its camera one pan/tilt step:
// 1 - left, 2 - right, 3 - up, 4 - down.
type Motorer interface {
	Motor(operation int) error
}

// MotorHold is how long Motor keeps a stream it started, unless the caller
// asks for something else.
const MotorHold = 10 * time.Second

// motorState is the stream's own viewer while Motor keeps the stream running.
type motorState struct {
	mu    sync.Mutex
	cons  *probe.Probe
	until time.Time
}

// Motor moves the camera behind the stream one step over the session the stream
// already has. If nobody is watching, the stream is started the same way a
// viewer would start it, because some cameras accept only one session. It is
// then kept for hold after the last step, so the next steps don't wait for the
// camera to connect again.
func (s *Stream) Motor(operation int, hold time.Duration) error {
	return s.WithMotor(hold, func(m Motorer) error {
		return m.Motor(operation)
	})
}

// WithMotor runs fn with the stream's motor source, starting and keeping the
// stream the way Motor does.
func (s *Stream) WithMotor(hold time.Duration, fn func(m Motorer) error) error {
	// One step at a time: steps that arrive while the camera connects wait
	// for that session.
	s.motor.mu.Lock()
	defer s.motor.mu.Unlock()

	m := s.motorer()
	if m == nil {
		cons := probe.Create("motor", url.Values{"video": {""}})
		if err := s.AddConsumer(cons); err != nil {
			return err
		}
		if m = s.motorer(); m == nil {
			s.RemoveConsumer(cons)
			return errors.New("streams: no source with a motor")
		}
		s.motor.cons = cons
	}

	if s.motor.cons != nil {
		s.motor.until = time.Now().Add(hold)
		time.AfterFunc(hold, s.motorRelease)
	}

	return fn(m)
}

// motorRelease stops the stream Motor started, unless a later step extended it.
func (s *Stream) motorRelease() {
	s.motor.mu.Lock()
	cons := s.motor.cons
	if cons == nil || time.Now().Before(s.motor.until) {
		s.motor.mu.Unlock()
		return
	}
	s.motor.cons = nil
	s.motor.mu.Unlock()

	s.RemoveConsumer(cons)
}

func (s *Stream) motorer() Motorer {
	for _, prod := range s.getProducers() {
		if m, ok := prod.connection().(Motorer); ok {
			return m
		}
	}
	return nil
}
