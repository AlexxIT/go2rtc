package streams

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
)

type motorTestProducer struct {
	preloadTestProducer
	steps *atomic.Int32
}

func (p *motorTestProducer) Motor(int) error {
	p.steps.Add(1)
	return nil
}

func newMotorTestStream(scheme string, connect time.Duration) (s *Stream, dials, steps *atomic.Int32) {
	dials, steps = new(atomic.Int32), new(atomic.Int32)
	HandleFunc(scheme, func(string) (core.Producer, error) {
		dials.Add(1)
		time.Sleep(connect)
		p := &motorTestProducer{steps: steps}
		p.done = make(chan struct{})
		p.Medias = []*core.Media{{
			Kind: core.KindVideo, Direction: core.DirectionRecvonly,
			Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
		}}
		return p, nil
	})
	return NewStream(scheme + ":camera"), dials, steps
}

func TestMotorConcurrent(t *testing.T) {
	s, dials, steps := newMotorTestStream("motortest-concurrent", 50*time.Millisecond)

	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := s.Motor(1, MotorHold); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if dials.Load() != 1 || steps.Load() != 3 {
		t.Fatalf("dials=%d steps=%d, want 1 and 3", dials.Load(), steps.Load())
	}
	if _, consumers := s.snapshot(); len(consumers) != 1 {
		t.Fatalf("consumers=%d, want 1", len(consumers))
	}
}

func TestMotorStartsIdleStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, dials, steps := newMotorTestStream("motortest-idle", 2*time.Second)

		for range 3 {
			if err := s.Motor(1, MotorHold); err != nil {
				t.Fatal(err)
			}
		}
		if dials.Load() != 1 || steps.Load() != 3 {
			t.Fatalf("dials=%d steps=%d, want 1 and 3", dials.Load(), steps.Load())
		}

		time.Sleep(MotorHold + time.Second)
		synctest.Wait()
		if s.motorer() != nil {
			t.Fatal("stream still running after MotorHold")
		}
	})
}

func TestMotorHoldCountsFromLastStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, dials, _ := newMotorTestStream("motortest-hold", 2*time.Second)

		for range 3 {
			if err := s.Motor(1, MotorHold); err != nil {
				t.Fatal(err)
			}
			time.Sleep(MotorHold - time.Second)
			synctest.Wait()
			if s.motorer() == nil {
				t.Fatal("stream stopped between steps")
			}
		}

		time.Sleep(2 * time.Second)
		synctest.Wait()
		if s.motorer() != nil || dials.Load() != 1 {
			t.Fatalf("stream still running after MotorHold, dials=%d", dials.Load())
		}
	})
}

func TestMotorHoldZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, steps := newMotorTestStream("motortest-zero", 2*time.Second)

		if err := s.Motor(1, 0); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s.motorer() != nil || steps.Load() != 1 {
			t.Fatalf("stream still running after the step, steps=%d", steps.Load())
		}
	})
}

func TestMotorKeepsViewerSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, dials, _ := newMotorTestStream("motortest-viewer", 2*time.Second)

		if err := s.Motor(1, MotorHold); err != nil {
			t.Fatal(err)
		}
		viewer := probe.Create("viewer", map[string][]string{"video": {""}})
		if err := s.AddConsumer(viewer); err != nil {
			t.Fatal(err)
		}

		// The hold ends, but the viewer is still there.
		time.Sleep(MotorHold + time.Second)
		synctest.Wait()
		if s.motorer() == nil || dials.Load() != 1 {
			t.Fatalf("viewer lost its session, dials=%d", dials.Load())
		}
		s.RemoveConsumer(viewer)
	})
}

func TestMotorWithoutMotor(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		s := newPreloadTestStream("nomotor", nil)
		if err := s.Motor(1, MotorHold); err == nil {
			t.Fatal("expected an error")
		}
		if s.getProducers()[0].connection() != nil {
			t.Fatal("stream left running")
		}
	})
}
