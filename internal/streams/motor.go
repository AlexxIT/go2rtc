package streams

import (
	"errors"
	"net/url"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/probe"
)

// Motorer is a source that can move its camera one pan/tilt step:
// 1 - left, 2 - right, 3 - up, 4 - down.
type Motorer interface {
	Motor(operation int) error
}

// motorHold keeps a stream opened by Motor running, so the next steps don't
// wait for the camera to connect again.
const motorHold = 10 * time.Second

// Motor moves the camera behind the stream one step over the session the stream
// already has. If nobody is watching, the stream is started the same way a
// viewer would start it, because some cameras accept only one session.
func (s *Stream) Motor(operation int) error {
	if m := s.motorer(); m != nil {
		return m.Motor(operation)
	}

	cons := probe.Create("motor", url.Values{"video": {""}})
	if err := s.AddConsumer(cons); err != nil {
		return err
	}

	m := s.motorer()
	if m == nil {
		s.RemoveConsumer(cons)
		return errors.New("streams: no source with a motor")
	}

	time.AfterFunc(motorHold, func() { s.RemoveConsumer(cons) })

	return m.Motor(operation)
}

func (s *Stream) motorer() Motorer {
	for _, prod := range s.getProducers() {
		if m, ok := prod.connection().(Motorer); ok {
			return m
		}
	}
	return nil
}
