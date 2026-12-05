package streams

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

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
	require.NoError(t, p.Dial())

	medias := p.GetMedias()
	require.Len(t, medias, 2)

	videoRecv, err := p.GetTrack(medias[0], medias[0].Codecs[0])
	require.NoError(t, err)
	audioRecv, err := p.GetTrack(medias[1], medias[1].Codecs[0])
	require.NoError(t, err)

	// Attach dummy consumer senders so Replace() / Senders() are exercised.
	core.NewSender(medias[0], medias[0].Codecs[0]).HandleRTP(videoRecv)
	core.NewSender(medias[1], medias[1].Codecs[0]).HandleRTP(audioRecv)

	p.start()
	<-initial.startCh
	t.Cleanup(p.stop)

	return p, videoRecv, audioRecv
}

func producerSnapshot(p *Producer) (core.Producer, []*core.Receiver) {
	p.mu.Lock()
	defer p.mu.Unlock()
	recvs := append([]*core.Receiver(nil), p.receivers...)
	return p.conn, recvs
}

func TestReconnectDelay(t *testing.T) {
	require.Equal(t, time.Second, reconnectDelay(0))
	require.Equal(t, time.Second, reconnectDelay(4))
	require.Equal(t, 5*time.Second, reconnectDelay(5))
	require.Equal(t, 5*time.Second, reconnectDelay(9))
	require.Equal(t, 10*time.Second, reconnectDelay(10))
	require.Equal(t, 10*time.Second, reconnectDelay(19))
	require.Equal(t, time.Minute, reconnectDelay(20))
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

	require.True(t, partial.stopped.Load(), "incomplete reconnect conn should be stopped")
	require.False(t, partial.started.Load(), "incomplete reconnect conn must not start worker")
	require.Equal(t, time.Second, retry.delay)

	conn, recvs := producerSnapshot(p)
	require.Same(t, initial, conn)
	require.Equal(t, []*core.Receiver{videoRecv, audioRecv}, recvs)
	require.Len(t, videoRecv.Senders(), 1)
	require.Len(t, audioRecv.Senders(), 1)

	// Next retry matches all tracks and swaps cleanly.
	full := newReconnectConn(core.CodecH264, core.CodecPCMA)
	HandleFunc("testsrc", func(string) (core.Producer, error) {
		return full, nil
	})

	retry.fn()
	<-full.startCh

	conn, recvs = producerSnapshot(p)
	require.Same(t, full, conn)
	require.Len(t, recvs, 2)
	require.NotSame(t, videoRecv, recvs[0])
	require.NotSame(t, audioRecv, recvs[1])
	require.Len(t, recvs[0].Senders(), 1)
	require.Len(t, recvs[1].Senders(), 1)
	require.Empty(t, retries)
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

	require.True(t, empty.stopped.Load())
	require.False(t, empty.started.Load())
	require.Equal(t, []time.Duration{
		time.Second, time.Second, time.Second, time.Second, time.Second,
		5 * time.Second, 5 * time.Second,
	}, delays)

	conn, recvs := producerSnapshot(p)
	require.Same(t, initial, conn)
	require.Equal(t, []*core.Receiver{videoRecv, audioRecv}, recvs)
}
