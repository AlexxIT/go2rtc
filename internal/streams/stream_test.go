package streams

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// These tests mutate package state and must not run in parallel.
func resetTestStreams(t *testing.T) {
	t.Helper()
	oldStreams, oldHandlers, oldRedirects := streams, handlers, redirects
	oldShutdown := shutdown.Swap(newShutdownState())
	t.Cleanup(func() {
		streams, handlers, redirects = oldStreams, oldHandlers, oldRedirects
		shutdown.Swap(oldShutdown).cancel()
	})
	streams = map[string]*Stream{}
	handlers = map[string]Handler{}
	redirects = map[string]Redirect{}
}

func TestProducerMetadataDuringDial(t *testing.T) {
	resetTestStreams(t)
	p := NewProducer("race:camera")
	HandleFunc("race", func(string) (core.Producer, error) {
		// Dial holds p.mu while calling the handler. Metadata must remain
		// readable here (for example during an FFmpeg loopback request).
		if got := p.source(); got != "race:camera" {
			t.Fatalf("source = %q", got)
		}
		if _, err := json.Marshal(p); err != nil {
			t.Fatal(err)
		}
		return &testProducer{}, nil
	})
	if err := p.Dial(); err != nil {
		t.Fatal(err)
	}
	p.stopUnused()
}

func TestStreamConcurrentSerialization(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("race", func(string) (core.Producer, error) { return &testProducer{}, nil })
	s, err := New("camera", "race:camera")
	if err != nil {
		t.Fatal(err)
	}
	p := s.producers[0]
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 100; i++ {
			if _, err := Patch("camera", "race:other"); err != nil {
				t.Error(err)
				return
			}
			if err := p.Dial(); err != nil {
				t.Error(err)
				return
			}
			p.stopUnused()
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 100; i++ {
			prod, cons := &testProducer{}, &testConsumer{}
			s.AddProducer(prod)
			s.AddInternalConsumer(cons)
			s.RemoveInternalConsumer(cons)
			s.RemoveProducer(prod)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 100; i++ {
			if _, err := json.Marshal(s); err != nil {
				t.Error(err)
				return
			}
			_ = AppendDOT(nil, s)
			_ = GetAllSources()
		}
	}()
	close(start)
	wg.Wait()
}

func TestStreamAlias(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("rtsp", func(url string) (core.Producer, error) { return nil, nil }) // bypass HasProducer

	// create stream with some source
	stream1, err := New("from_yaml", "rtsp://example.com/does_not_matter")
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 1 {
		t.Fatalf("len(streams) = %d, want 1", len(streams))
	}

	// ask another unnamed stream that links go2rtc
	query, err := url.ParseQuery("src=rtsp://localhost:8554/from_yaml?video")
	if err != nil {
		t.Fatal(err)
	}
	stream2, err := GetOrPatch(query)
	if err != nil {
		t.Fatal(err)
	}

	// check stream is same
	if stream1 != stream2 {
		t.Fatalf("different streams: %p and %p", stream1, stream2)
	}
	if Get(query.Get("src")) != stream1 {
		t.Fatal("alias does not resolve to the original stream")
	}
	if len(streams) != 2 {
		t.Fatalf("len(streams) = %d, want 2", len(streams))
	}
}

func TestStreamTemplate(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("rtsp", func(url string) (core.Producer, error) { return nil, nil })   // bypass HasProducer
	HandleFunc("ffmpeg", func(url string) (core.Producer, error) { return nil, nil }) // bypass HasProducer

	// config from yaml
	stream1, err := New("camera.from_hass", "ffmpeg:{input}#video=copy")
	if err != nil {
		t.Fatal(err)
	}
	// request from hass
	stream2, err := Patch("camera.from_hass", "rtsp://example.com")
	if err != nil {
		t.Fatal(err)
	}

	if stream1 != stream2 {
		t.Fatalf("different streams: %p and %p", stream1, stream2)
	}
	if got := stream1.producers[0].url; got != "ffmpeg:rtsp://example.com#video=copy" {
		t.Fatalf("source = %q, want ffmpeg:rtsp://example.com#video=copy", got)
	}
}

type cleanupTestProducer struct {
	core.Connection
	onStop func()
}

func (p *cleanupTestProducer) Start() error { return nil }

func (p *cleanupTestProducer) Stop() error {
	p.onStop()
	return p.Connection.Stop()
}

func TestStopProducersDoesNotHoldStreamLock(t *testing.T) {
	s := NewStream(nil)
	conn := &cleanupTestProducer{onStop: func() {
		// Stop may call back into the same stream to detach an input.
		if !s.mu.TryLock() {
			t.Error("stream lock held during producer stop")
			return
		}
		s.mu.Unlock()
	}}
	p := &Producer{conn: conn, state: stateTracks}
	s.producers = []*Producer{p}

	s.stopProducers()

	if p.state != stateNone {
		t.Fatal("producer was not stopped")
	}
}

func TestStopProducersRechecksPending(t *testing.T) {
	s := NewStream(nil)
	first := &Producer{
		conn: &cleanupTestProducer{onStop: func() {
			// A consumer starts matching before cleanup reaches the next producer.
			s.pending.Add(1)
		}},
		state: stateTracks,
	}
	second := &Producer{conn: &testProducer{}, state: stateTracks}
	s.producers = []*Producer{first, second}

	s.stopProducers()
	if first.state != stateNone || second.state != stateTracks {
		t.Fatal("cleanup stopped a producer during consumer negotiation")
	}

	// The next cleanup can stop the unused producer once matching finishes.
	s.pending.Add(-1)
	s.stopProducers()
	if second.state != stateNone {
		t.Fatal("unused producer was not stopped after negotiation")
	}
}

func TestStopStopsActiveProducers(t *testing.T) {
	resetTestStreams(t)
	s := NewStream(nil)
	var stopped bool
	conn := &cleanupTestProducer{onStop: func() {
		stopped = true
	}}
	p := &Producer{conn: conn, state: stateStart, workerID: 1}
	cons := &testConsumer{}
	s.producers = []*Producer{p}
	s.consumers = []core.Consumer{cons}
	streams["test"] = s

	Stop(context.Background())

	if !stopped {
		t.Fatal("producer Stop was not called")
	}
	if len(s.consumers) != 0 {
		t.Fatalf("len(consumers) = %d, want 0", len(s.consumers))
	}
	if p.state != stateNone {
		t.Fatalf("producer state = %d, want %d", p.state, stateNone)
	}
	if p.workerID != 2 {
		t.Fatalf("producer workerID = %d, want 2", p.workerID)
	}
	if p.conn != nil {
		t.Fatal("producer conn was not cleared")
	}
}

type blockedShutdownConsumer struct {
	testConsumer
	stopping chan struct{}
	release  chan struct{}
}

func (c *blockedShutdownConsumer) Stop() error {
	close(c.stopping)
	<-c.release
	return nil
}

func TestShutdownStopsProducersWhileConsumerIsBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resetTestStreams(t)
		consumer := &blockedShutdownConsumer{stopping: make(chan struct{}), release: make(chan struct{})}
		producerStopped := make(chan struct{})
		s := &Stream{
			producers: []*Producer{{
				state: stateStart,
				conn:  &cleanupTestProducer{onStop: func() { close(producerStopped) }},
			}},
			consumers: []core.Consumer{consumer},
		}
		streams["camera"], streams["alias"] = s, s

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		returned := make(chan struct{})
		go func() {
			Stop(ctx)
			close(returned)
		}()
		<-consumer.stopping
		synctest.Wait()
		select {
		case <-producerStopped:
		default:
			t.Error("producer stop is waiting for the consumer")
		}
		if err := s.AddConsumer(&testConsumer{}); !errors.Is(err, errShuttingDown) {
			t.Errorf("AddConsumer during shutdown = %v", err)
		}
		if err := s.Publish("unused:destination"); !errors.Is(err, errShuttingDown) {
			t.Errorf("Publish during shutdown = %v", err)
		}

		<-returned
		if ctx.Err() != context.DeadlineExceeded {
			t.Error("shutdown returned before completion or deadline")
		}
		close(consumer.release)
	})
}
