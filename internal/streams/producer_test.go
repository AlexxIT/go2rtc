package streams

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
)

func TestProducerMarshalJSON(t *testing.T) {
	const source = "ffmpeg:camera#raw=\"test\"\n"
	for _, tt := range []struct {
		name string
		conn core.Producer
		want string
	}{
		{"idle", nil, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"empty", &testProducer{}, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"active", &testProducer{Connection: core.Connection{Source: "exec:ffmpeg"}}, `{"source":"exec:ffmpeg","url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"existing", &testProducer{Connection: core.Connection{URL: "rtsp://camera"}}, `{"url":"rtsp://camera"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Producer{url: source, conn: tt.conn}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Fatalf("JSON = %s, want %s", b, tt.want)
			}
		})
	}
}

func TestStopUnusedProducer(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000})
	viewer := core.NewSender(nil, video.Codec).WithParent(video)
	defer viewer.Close()

	mic1 := core.NewReceiver(nil, codec)
	mic2 := core.NewReceiver(nil, codec)
	micSender := core.NewSender(nil, codec).WithParent(mic2)
	defer micSender.Close()

	p := &Producer{
		state:     stateStart,
		receivers: []*core.Receiver{video},
		senders:   []*core.Receiver{mic1, mic2},
	}
	s := &Stream{producers: []*Producer{p}}

	// Forget the disconnected microphone while retaining the active one.
	s.stopProducers()
	if len(p.senders) != 1 || p.senders[0] != mic2 {
		t.Fatalf("senders = %v, want only mic2", p.senders)
	}
	if p.state != stateStart {
		t.Fatal("producer stopped with active tracks")
	}

	// A microphone alone must keep the producer running.
	viewer.Close()
	s.stopProducers()
	if p.state != stateStart {
		t.Fatal("producer stopped with active backchannel")
	}

	// Closing the last microphone must stop the producer.
	micSender.Close()
	s.stopProducers()
	if p.state != stateNone || len(p.senders) != 0 {
		t.Fatal("unused producer was not stopped")
	}
}

type testTrackCleanupProducer struct {
	testProducer
	cleanups int
}

func (p *testTrackCleanupProducer) StopUnusedTracks() {
	p.cleanups++
}

func TestStopUnusedTracks(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	track := core.NewReceiver(nil, codec)
	viewer := core.NewSender(nil, codec).WithParent(track)
	defer viewer.Close()
	conn := &testTrackCleanupProducer{}
	p := &Producer{
		conn:      conn,
		state:     stateStart,
		receivers: []*core.Receiver{track},
	}

	// Cleanup is independent of the existence of backchannel tracks.
	p.stopUnused()
	if conn.cleanups != 1 || p.state != stateStart {
		t.Fatal("cleanup not called for a running receive-only producer")
	}

	mic := core.NewReceiver(nil, codec)
	sender := core.NewSender(nil, codec).WithParent(mic)
	defer sender.Close()
	p.senders = append(p.senders, mic)
	p.stopUnused()
	if conn.cleanups != 2 || len(p.senders) != 1 || p.state != stateStart {
		t.Fatal("cleanup not called with active input tracks")
	}

	mic.Close()
	p.stopUnused()
	if conn.cleanups != 3 || len(p.senders) != 0 || p.state != stateStart {
		t.Fatal("cleanup not called after closing input tracks")
	}
}

func TestStopUnusedProducerWithViewer(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	track := core.NewReceiver(nil, codec)
	viewer := core.NewSender(nil, codec).WithParent(track)
	defer viewer.Close()

	mic := core.NewReceiver(nil, codec)
	sender := core.NewSender(nil, codec).WithParent(mic)
	sender.Close()

	p := &Producer{
		state:     stateStart,
		receivers: []*core.Receiver{track},
		senders:   []*core.Receiver{mic},
	}
	p.stopUnused()
	if len(p.senders) != 0 {
		t.Fatal("inactive backchannel was not removed")
	}
	if p.state != stateStart {
		t.Fatal("producer stopped with an active viewer")
	}
}

func newReconnectTestProducer() *backchannelTestProducer {
	return &backchannelTestProducer{
		Connection: core.Connection{
			Medias: []*core.Media{{
				Kind:      core.KindVideo,
				Direction: core.DirectionRecvonly,
				Codecs:    []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
			}},
		},
		done: make(chan struct{}),
	}
}

func TestReconnectDoesNotBlockOtherProducer(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		old := newReconnectTestProducer()
		replacement := newReconnectTestProducer()
		fallback := newReconnectTestProducer()

		media := old.Medias[0]
		track, err := old.GetTrack(media, media.Codecs[0])
		if err != nil {
			t.Fatal(err)
		}
		packets := make(chan *core.Packet, 1)
		viewer := core.NewSender(media, track.Codec)
		viewer.Handler = func(pkt *core.Packet) { packets <- pkt }
		viewer.HandleRTP(track)
		defer viewer.Close()

		p := &Producer{
			url:       "reconnect:camera",
			conn:      old,
			state:     stateStart,
			workerID:  1,
			receivers: []*core.Receiver{track},
		}
		s := &Stream{producers: []*Producer{p}}
		s.AddProducer(fallback)
		cons := probe.Create("probe", url.Values{"video": {""}})

		HandleFunc("reconnect", func(string) (core.Producer, error) {
			// Simulate a source requesting the same stream during reconnect.
			if !p.mu.TryLock() {
				t.Fatal("producer lock held during reconnect dial")
			}
			p.mu.Unlock()

			if p.Dial() != errReconnecting || p.GetMedias() != nil {
				t.Fatal("reconnecting producer is available for negotiation")
			}
			if _, err := p.GetTrack(media, track.Codec); err != errReconnecting {
				t.Fatal("GetTrack accepted a reconnecting producer")
			}
			if err := p.AddTrack(media, track.Codec, track); err != errReconnecting {
				t.Fatal("AddTrack accepted a reconnecting producer")
			}

			// A new consumer must be able to use a healthy source instead.
			if err := s.AddConsumer(cons); err != nil {
				t.Fatalf("fallback producer unavailable: %v", err)
			}
			if len(fallback.Receivers) != 1 || len(fallback.Receivers[0].Senders()) == 0 {
				t.Fatal("consumer was not attached to the fallback producer")
			}

			return replacement, nil
		})

		p.reconnect(1, 0)
		// Stop the replacement and join its worker even if an assertion fails.
		defer func() {
			viewer.Close()
			s.RemoveConsumer(cons)
			synctest.Wait()
		}()
		synctest.Wait()

		if p.conn != replacement || !p.started() || len(p.receivers) != 1 {
			t.Fatal("replacement producer was not installed")
		}
		if len(track.Senders()) != 0 || !viewer.HasParent() {
			t.Fatal("existing consumer was not moved to the replacement track")
		}

		// The old consumer must receive packets from the replacement connection.
		pkt := &core.Packet{}
		p.receivers[0].Input(pkt)
		synctest.Wait()
		select {
		case got := <-packets:
			if got != pkt {
				t.Fatal("unexpected packet from replacement")
			}
		default:
			t.Fatal("existing consumer did not receive a packet")
		}
	})
}

func TestStopDuringReconnect(t *testing.T) {
	resetTestStreams(t)

	old := newReconnectTestProducer()
	replacement := newReconnectTestProducer()
	media := old.Medias[0]
	track, err := old.GetTrack(media, media.Codecs[0])
	if err != nil {
		t.Fatal(err)
	}
	viewer := core.NewSender(media, track.Codec).WithParent(track)
	defer viewer.Close()

	p := &Producer{
		url:       "reconnect:camera",
		conn:      old,
		state:     stateStart,
		workerID:  1,
		receivers: []*core.Receiver{track},
	}
	s := &Stream{producers: []*Producer{p}}

	HandleFunc("reconnect", func(string) (core.Producer, error) {
		if !p.mu.TryLock() {
			t.Fatal("producer lock held during reconnect dial")
		}
		p.mu.Unlock()

		// The last consumer disconnects before the source finishes dialing.
		viewer.Close()
		s.stopProducers()
		if p.state != stateNone || p.conn != nil || p.workerID != 2 {
			t.Fatal("producer was not stopped during reconnect")
		}

		return replacement, nil
	})

	p.reconnect(1, 0)

	// The late result must be closed, not installed or started.
	select {
	case <-replacement.done:
	default:
		t.Fatal("obsolete connection was not closed")
	}
	if p.conn != nil || p.state != stateNone || p.workerID != 2 {
		t.Fatal("obsolete reconnect restored a stopped producer")
	}
}

func TestStopDuringReconnectBackoff(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		old := newReconnectTestProducer()
		p := &Producer{
			url:      "reconnect:camera",
			conn:     old,
			state:    stateStart,
			workerID: 1,
		}
		attempts := 0
		HandleFunc("reconnect", func(string) (core.Producer, error) {
			attempts++
			return nil, errors.New("camera offline")
		})

		// Failed reconnects keep the producer unavailable during backoff.
		p.reconnect(1, 0)
		if p.Dial() != errReconnecting {
			t.Fatal("producer available during reconnect backoff")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}

		// Stopping invalidates the scheduled retry without opening a new source.
		p.stopUnused()
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts != 2 || p.state != stateNone || p.conn != nil {
			t.Fatal("reconnect continued after stop")
		}
	})
}

type startTestProducer struct {
	core.Connection
	duration time.Duration
	err      error
}

func (p *startTestProducer) Start() error {
	time.Sleep(p.duration)
	return p.err
}

func TestReconnectAfterStartFailure(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"error", errors.New("start failed")},
		{"nil", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetTestStreams(t)

			synctest.Test(t, func(t *testing.T) {
				conn := &startTestProducer{err: tt.err}
				p := &Producer{
					url:      "reconnect:camera",
					conn:     conn,
					state:    stateStart,
					workerID: 1,
				}
				defer func() {
					p.stopUnused()
					// Let the pending worker finish its reconnect delay.
					time.Sleep(time.Second)
					synctest.Wait()
				}()

				var attempts atomic.Int32
				HandleFunc("reconnect", func(string) (core.Producer, error) {
					// Bound the number of failures so the test cannot spin forever.
					if attempts.Add(1) > 2 {
						return newReconnectTestProducer(), nil
					}
					return &startTestProducer{err: tt.err}, nil
				})

				go p.worker(conn, 1)
				synctest.Wait()
				if attempts.Load() != 0 || p.Dial() != errReconnecting {
					t.Fatal("producer did not enter reconnect backoff")
				}

				// Successful dialing must not bypass the delay between failures.
				for want := int32(1); want <= 2; want++ {
					time.Sleep(time.Second)
					synctest.Wait()
					if got := attempts.Load(); got != want {
						t.Fatalf("attempts = %d, want %d", got, want)
					}
				}
			})
		})
	}
}

func TestReconnectAfterLongRunningProducer(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		conn := &startTestProducer{duration: 2 * time.Second, err: errors.New("disconnected")}
		p := &Producer{
			url:      "reconnect:camera",
			conn:     conn,
			state:    stateStart,
			workerID: 1,
		}
		defer func() {
			p.stopUnused()
			synctest.Wait()
		}()

		attempts := 0
		HandleFunc("reconnect", func(string) (core.Producer, error) {
			attempts++
			return newReconnectTestProducer(), nil
		})

		go p.worker(conn, 1)
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()

		// A previously working producer should reconnect immediately.
		if attempts != 1 || !p.started() {
			t.Fatal("reconnect was delayed after a long-running producer stopped")
		}
	})
}

func TestStopDuringStartFailureBackoff(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		conn := &startTestProducer{err: errors.New("start failed")}
		p := &Producer{
			url:      "reconnect:camera",
			conn:     conn,
			state:    stateStart,
			workerID: 1,
		}
		defer p.stopUnused()

		attempts := 0
		HandleFunc("reconnect", func(string) (core.Producer, error) {
			attempts++
			return newReconnectTestProducer(), nil
		})

		go p.worker(conn, 1)
		synctest.Wait()
		p.stopUnused()

		// The pending worker must not reopen an unused producer.
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts != 0 || p.state != stateNone || p.conn != nil {
			t.Fatal("reconnect continued after stop")
		}
	})
}

type reconnectConn struct {
	core.Connection
	startCh chan struct{}
	stopCh  chan error
	stopped atomic.Bool
	started atomic.Bool
}

func newReconnectConn(codecs ...string) *reconnectConn {
	medias := make([]*core.Media, 0, len(codecs))
	for _, name := range codecs {
		kind := core.KindVideo
		if name == core.CodecPCMA || name == core.CodecOpus {
			kind = core.KindAudio
		}
		medias = append(medias, &core.Media{
			Kind:      kind,
			Direction: core.DirectionRecvonly,
			Codecs:    []*core.Codec{{Name: name}},
		})
	}
	return &reconnectConn{
		Connection: core.Connection{Medias: medias},
		startCh:    make(chan struct{}, 1),
		stopCh:     make(chan error, 1),
	}
}

func (c *reconnectConn) Start() error {
	c.started.Store(true)
	select {
	case c.startCh <- struct{}{}:
	default:
	}
	return <-c.stopCh
}

func (c *reconnectConn) disconnect(err error) {
	if c.stopped.CompareAndSwap(false, true) {
		c.stopCh <- err
		close(c.stopCh)
	}
}

func (c *reconnectConn) Stop() error {
	c.disconnect(nil)
	return c.Connection.Stop()
}

type recordedRetry struct {
	delay time.Duration
	fn    func()
}

func stubReconnectTimers(t *testing.T) <-chan recordedRetry {
	t.Helper()
	prev := afterFunc
	ch := make(chan recordedRetry, 8)
	afterFunc = func(d time.Duration, f func()) *time.Timer {
		ch <- recordedRetry{delay: d, fn: f}
		return &time.Timer{}
	}
	t.Cleanup(func() { afterFunc = prev })
	return ch
}

func setupStartedProducer(t *testing.T, url string, initial *reconnectConn) (*Producer, *core.Receiver, *core.Receiver) {
	t.Helper()
	HandleFunc("testsrc", func(string) (core.Producer, error) {
		return initial, nil
	})
	t.Cleanup(func() { delete(handlers, "testsrc") })

	p := NewProducer(url)
	if err := p.Dial(); err != nil {
		t.Fatalf("Dial() error = %v", err)
	}

	medias := p.GetMedias()
	if len(medias) != 2 {
		t.Fatalf("len(medias) = %d, want 2", len(medias))
	}

	videoRecv, err := p.GetTrack(medias[0], medias[0].Codecs[0])
	if err != nil {
		t.Fatalf("GetTrack(video) error = %v", err)
	}
	audioRecv, err := p.GetTrack(medias[1], medias[1].Codecs[0])
	if err != nil {
		t.Fatalf("GetTrack(audio) error = %v", err)
	}

	// Attach dummy consumer senders so Replace() / Senders() are exercised.
	videoSender := core.NewSender(medias[0], medias[0].Codecs[0])
	videoSender.HandleRTP(videoRecv)
	audioSender := core.NewSender(medias[1], medias[1].Codecs[0])
	audioSender.HandleRTP(audioRecv)

	p.start()
	<-initial.startCh
	t.Cleanup(func() {
		videoSender.Close()
		audioSender.Close()
		p.stopUnused()
	})

	return p, videoRecv, audioRecv
}

func producerSnapshot(p *Producer) (core.Producer, []*core.Receiver) {
	p.mu.Lock()
	defer p.mu.Unlock()
	recvs := append([]*core.Receiver(nil), p.receivers...)
	return p.conn, recvs
}

func TestReconnectDelay(t *testing.T) {
	for _, tt := range []struct {
		retry int
		want  time.Duration
	}{
		{0, time.Second},
		{4, time.Second},
		{5, 5 * time.Second},
		{9, 5 * time.Second},
		{10, 10 * time.Second},
		{19, 10 * time.Second},
		{20, time.Minute},
	} {
		if got := reconnectDelay(tt.retry); got != tt.want {
			t.Fatalf("reconnectDelay(%d) = %v, want %v", tt.retry, got, tt.want)
		}
	}
}

func TestProducerReconnectPartialTracksRetriesWithBackoff(t *testing.T) {
	retries := stubReconnectTimers(t)
	initial := newReconnectConn(core.CodecH264, core.CodecPCMA)
	p, videoRecv, audioRecv := setupStartedProducer(t, "testsrc://partial", initial)

	// Reconnected source changed video H264 -> H265 while audio PCMA still matches.
	partial := newReconnectConn(core.CodecH265, core.CodecPCMA)
	HandleFunc("testsrc", func(string) (core.Producer, error) {
		return partial, nil
	})

	initial.disconnect(errors.New("EOF"))
	retry := <-retries

	if !partial.stopped.Load() {
		t.Fatal("incomplete reconnect conn should be stopped")
	}
	if partial.started.Load() {
		t.Fatal("incomplete reconnect conn must not start worker")
	}
	if retry.delay != time.Second {
		t.Fatalf("retry.delay = %v, want %v", retry.delay, time.Second)
	}

	conn, recvs := producerSnapshot(p)
	if conn != initial {
		t.Fatal("expected producer conn to remain initial")
	}
	if !slices.Equal(recvs, []*core.Receiver{videoRecv, audioRecv}) {
		t.Fatalf("receivers = %v, want [%v %v]", recvs, videoRecv, audioRecv)
	}
	if len(videoRecv.Senders()) != 1 {
		t.Fatalf("len(videoRecv.Senders()) = %d, want 1", len(videoRecv.Senders()))
	}
	if len(audioRecv.Senders()) != 1 {
		t.Fatalf("len(audioRecv.Senders()) = %d, want 1", len(audioRecv.Senders()))
	}

	// Next retry matches all tracks and swaps cleanly.
	full := newReconnectConn(core.CodecH264, core.CodecPCMA)
	HandleFunc("testsrc", func(string) (core.Producer, error) {
		return full, nil
	})

	retry.fn()
	<-full.startCh

	conn, recvs = producerSnapshot(p)
	if conn != full {
		t.Fatal("expected producer conn to swap to full")
	}
	if len(recvs) != 2 {
		t.Fatalf("len(recvs) = %d, want 2", len(recvs))
	}
	if recvs[0] == videoRecv {
		t.Fatal("expected video receiver to be replaced")
	}
	if recvs[1] == audioRecv {
		t.Fatal("expected audio receiver to be replaced")
	}
	if len(recvs[0].Senders()) != 1 {
		t.Fatalf("len(recvs[0].Senders()) = %d, want 1", len(recvs[0].Senders()))
	}
	if len(recvs[1].Senders()) != 1 {
		t.Fatalf("len(recvs[1].Senders()) = %d, want 1", len(recvs[1].Senders()))
	}
	if len(retries) != 0 {
		t.Fatalf("expected no queued retries, got %d", len(retries))
	}
}

func TestProducerReconnectZeroTracksBacksOffInsteadOfResettingRetry(t *testing.T) {
	retries := stubReconnectTimers(t)
	initial := newReconnectConn(core.CodecH264, core.CodecPCMA)
	p, videoRecv, audioRecv := setupStartedProducer(t, "testsrc://zero", initial)

	empty := newReconnectConn()
	HandleFunc("testsrc", func(string) (core.Producer, error) {
		return empty, nil
	})

	initial.disconnect(errors.New("EOF"))

	// Walk 6 failed retries cleanly and verify retry count advances to the 5s tier.
	var delays []time.Duration
	for i := 0; i < 6; i++ {
		r := <-retries
		delays = append(delays, r.delay)
		HandleFunc("testsrc", func(string) (core.Producer, error) {
			return newReconnectConn(), nil
		})
		r.fn()
	}
	last := <-retries
	delays = append(delays, last.delay)

	if !empty.stopped.Load() {
		t.Fatal("empty reconnect conn should be stopped")
	}
	if empty.started.Load() {
		t.Fatal("empty reconnect conn must not start worker")
	}
	wantDelays := []time.Duration{
		time.Second, time.Second, time.Second, time.Second, time.Second,
		5 * time.Second, 5 * time.Second,
	}
	if !slices.Equal(delays, wantDelays) {
		t.Fatalf("delays = %v, want %v", delays, wantDelays)
	}

	conn, recvs := producerSnapshot(p)
	if conn != initial {
		t.Fatal("expected producer conn to remain initial")
	}
	if !slices.Equal(recvs, []*core.Receiver{videoRecv, audioRecv}) {
		t.Fatalf("receivers = %v, want [%v %v]", recvs, videoRecv, audioRecv)
	}
}
