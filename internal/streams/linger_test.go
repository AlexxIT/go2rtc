package streams

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// lingerTestStream is a running producer with one receiver that just got a
// packet. It lingers 15 s.
func lingerTestStream(conn core.Producer) (*Stream, *Producer, *core.Receiver) {
	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000})
	p := &Producer{
		url:       "linger:camera#linger=15",
		conn:      conn,
		state:     stateStart,
		workerID:  1,
		receivers: []*core.Receiver{video},
	}
	video.WriteRTP(&core.Packet{})
	return &Stream{producers: []*Producer{p}}, p, video
}

// feed sends a packet every half second until the returned func is called.
func feed(video *core.Receiver) (stop func()) {
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				video.WriteRTP(&core.Packet{})
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}

func TestLinger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stops atomic.Int32
		s, p, video := lingerTestStream(&cleanupTestProducer{onStop: func() { stops.Add(1) }})
		defer feed(video)()
		check := func(want state, when string) {
			t.Helper()
			synctest.Wait()
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.state != want {
				t.Fatalf("state = %d %s, want %d", p.state, when, want)
			}
		}

		s.stopProducers()
		time.Sleep(10 * time.Second)
		check(stateStart, "in the linger time")

		// A viewer that comes back keeps the connection.
		viewer := core.NewSender(nil, video.Codec).WithParent(video)
		s.stopProducers()
		time.Sleep(time.Minute)
		check(stateStart, "with a viewer")

		// The time starts again when it leaves.
		viewer.Close()
		s.stopProducers()
		time.Sleep(14 * time.Second)
		s.stopProducers()
		check(stateStart, "after 14 s")
		time.Sleep(2 * time.Second)
		check(stateNone, "after 16 s")
		if n := stops.Load(); n != 1 {
			t.Fatalf("connection stopped %d times, want 1", n)
		}
	})
}

// The time can end while a new consumer negotiates its tracks.
func TestLingerPendingConsumer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, video := lingerTestStream(&testProducer{})
		defer feed(video)()
		s.stopProducers()
		s.pending.Add(1)
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if !p.started() {
			t.Fatal("producer stopped during negotiation")
		}

		// The negotiation failed, and the time is over.
		s.pending.Add(-1)
		s.stopProducers()
		if p.started() {
			t.Fatal("unused producer was not stopped after negotiation")
		}
	})
}

// A connection that ends with no viewer must not be opened again.
func TestLingerDoesNotReconnect(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		conn := &startTestProducer{duration: 5 * time.Second}
		s, p, video := lingerTestStream(conn)
		defer feed(video)()
		dials := 0
		HandleFunc("linger", func(string) (core.Producer, error) {
			dials++
			return newReconnectTestProducer(), nil
		})

		go p.worker(conn, 1)
		s.stopProducers()
		time.Sleep(time.Minute)
		synctest.Wait()
		if dials != 0 || p.state != stateNone || p.conn != nil {
			t.Fatalf("dials = %d, state = %d, want a stopped producer", dials, p.state)
		}
	})
}

// A frozen camera needs a new connection, so a viewer that comes back must not
// join the old one.
func TestLingerNeedsVideo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, video := lingerTestStream(&testProducer{})
		stop := feed(video)
		s.stopProducers()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if !p.started() {
			t.Fatal("producer stopped while video arrives")
		}
		stop()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if p.started() {
			t.Fatal("frozen producer lingers")
		}
	})

	synctest.Test(t, func(t *testing.T) {
		s, p, video := lingerTestStream(&testProducer{})
		viewer := core.NewSender(nil, video.Codec).WithParent(video)

		// Audio alone does not count for a camera.
		audio := core.NewReceiver(nil, &core.Codec{Name: core.CodecPCMU, ClockRate: 8000})
		p.receivers = append(p.receivers, audio)
		time.Sleep(3 * time.Second)
		audio.WriteRTP(&core.Packet{})

		viewer.Close()
		s.stopProducers()
		if p.started() {
			t.Fatal("producer that froze before the viewer left lingers")
		}
	})
}

// A producer that never started has no connection worth keeping.
func TestLingerOnlyRunning(t *testing.T) {
	s, p, _ := lingerTestStream(&testProducer{})
	p.state = stateTracks
	s.stopProducers()
	if p.state != stateNone {
		t.Fatal("producer that did not start lingers")
	}
}

func TestSourceLinger(t *testing.T) {
	for source, want := range map[string]time.Duration{
		"rtsp://camera":                         0,
		"rtsp://camera#linger=15":               15 * time.Second,
		"webrtc:ws://cam#format=lake#linger=15": 15 * time.Second,
		"rtsp://camera#linger=0":                0,
		"rtsp://camera#linger=-5":               -5 * time.Second,
		"rtsp://camera#linger=bad":              0,
		"rtsp://camera?linger=15":               0,
	} {
		if got := sourceLinger(source); got != want {
			t.Errorf("sourceLinger(%q) = %s, want %s", source, got, want)
		}
	}
}

// A deleted or replaced stream must close its connection, for example when the
// camera is stopped or gets a new source.
func TestLingerEndsWithStream(t *testing.T) {
	for name, remove := range map[string]func(){
		"delete":  func() { Delete("camera") },
		"replace": func() { _, _ = New("camera", "linger:camera2") },
	} {
		t.Run(name, func(t *testing.T) {
			resetTestStreams(t)
			HandleFunc("linger", nil)

			synctest.Test(t, func(t *testing.T) {
				s, p, video := lingerTestStream(&testProducer{})
				streams["camera"] = s
				streams["alias"] = s
				s.stopProducers()

				remove()
				synctest.Wait()
				if !p.started() {
					t.Fatal("producer stopped while the stream has another name")
				}

				Delete("alias")
				synctest.Wait()
				if p.started() {
					t.Fatal("producer lingers without a stream")
				}

				// A viewer keeps its producer, which then does not linger.
				streams["camera"] = s
				s.retired.Store(false)
				p.mu.Lock()
				p.state, p.receivers, p.conn = stateStart, []*core.Receiver{video}, &testProducer{}
				p.mu.Unlock()
				viewer := core.NewSender(nil, video.Codec).WithParent(video)
				remove()
				synctest.Wait()
				if !p.started() {
					t.Fatal("producer stopped with a viewer")
				}
				viewer.Close()
				s.stopProducers()
				if p.started() {
					t.Fatal("producer of a removed stream lingers")
				}
			})
		})
	}
}
