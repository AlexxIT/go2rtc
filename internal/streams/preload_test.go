package streams

import (
	"testing"
	"testing/synctest"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type preloadTestProducer struct {
	core.Connection
	onGetMedias func()
	done        chan struct{}
}

func (p *preloadTestProducer) GetMedias() []*core.Media {
	if p.onGetMedias != nil {
		p.onGetMedias()
	}
	return p.Medias
}

func (p *preloadTestProducer) Start() error {
	<-p.done
	return nil
}

func (p *preloadTestProducer) Stop() error {
	close(p.done)
	return p.Connection.Stop()
}

func newPreloadTestStream(name string, onGetMedias func()) *Stream {
	scheme := "preloadtest-" + name
	HandleFunc(scheme, func(string) (core.Producer, error) {
		p := &preloadTestProducer{onGetMedias: onGetMedias, done: make(chan struct{})}
		p.Medias = []*core.Media{{
			Kind: core.KindVideo, Direction: core.DirectionRecvonly,
			Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
		}}
		return p, nil
	})
	s := NewStream(scheme + ":camera")
	streams[name] = s
	return s
}

func TestPreloadConcurrent(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		newPreloadTestStream("slow", func() {
			close(entered)
			<-release
		})
		fast := newPreloadTestStream("fast", nil)
		defer func() {
			_ = DelPreload("slow")
			_ = DelPreload("fast")
		}()

		done := make(chan error, 1)
		go func() { done <- AddPreload("slow", "video") }()
		defer func() {
			close(release)
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
		<-entered

		// Fail without deadlocking if the pending add holds the global mutex.
		if !preloadsMu.TryLock() {
			t.Fatal("preload mutex held while connecting to a producer")
		}
		preloadsMu.Unlock()

		if GetPreloads()["slow"] != nil {
			t.Fatal("pending preload is already visible")
		}
		if err := AddPreload("fast", "video"); err != nil {
			t.Fatal(err)
		}
		if GetPreloads()["fast"] == nil || len(fast.consumers) != 1 {
			t.Fatal("fast preload missing")
		}
		if err := DelPreload("fast"); err != nil {
			t.Fatal(err)
		}
		if GetPreloads()["fast"] != nil || len(fast.consumers) != 0 {
			t.Fatal("fast preload left behind")
		}
	})
}

func TestPreloadReplace(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		s := newPreloadTestStream("camera", nil)
		defer func() { _ = DelPreload("camera") }()

		if err := AddPreload("camera", "video"); err != nil {
			t.Fatal(err)
		}
		prev := GetPreloads()["camera"]
		conn := s.producers[0].conn
		if prev == nil || len(s.consumers) != 1 || s.consumers[0] != prev.Cons {
			t.Fatal("initial preload missing")
		}

		if err := AddPreload("camera", "audio"); err == nil {
			t.Fatal("expected unmatched audio to fail")
		}
		if GetPreloads()["camera"] != prev || len(s.consumers) != 1 || s.consumers[0] != prev.Cons {
			t.Fatal("failed replacement removed the previous preload")
		}

		if err := AddPreload("camera", "video=h264"); err != nil {
			t.Fatal(err)
		}
		next := GetPreloads()["camera"]
		if next == nil || next == prev || next.Query != "video=h264" || len(s.consumers) != 1 || s.consumers[0] != next.Cons {
			t.Fatal("preload was not replaced")
		}
		if s.producers[0].conn != conn || !s.producers[0].started() {
			t.Fatal("replacement restarted the producer")
		}
		if prev.Cons.Senders[0].State() != "closed" {
			t.Fatal("previous consumer is still active")
		}
	})
}

func TestPreloadConcurrentReplaceDelete(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		calls := 0
		s := newPreloadTestStream("camera", func() {
			calls++
			if calls == 2 {
				close(entered)
				<-release
			}
		})
		defer func() { _ = DelPreload("camera") }()

		if err := AddPreload("camera", "video"); err != nil {
			t.Fatal(err)
		}
		prev := GetPreloads()["camera"]
		conn := s.producers[0].conn.(*preloadTestProducer)

		done := make(chan error, 1)
		go func() { done <- AddPreload("camera", "video=h264") }()
		<-entered

		// The previous preload can be deleted while its replacement is pending.
		if !preloadsMu.TryLock() {
			close(release)
			<-done
			t.Fatal("preload mutex held during replacement")
		}
		preloadsMu.Unlock()

		if err := DelPreload("camera"); err != nil {
			t.Error(err)
		}
		if GetPreloads()["camera"] != nil || len(s.consumers) != 0 {
			t.Error("previous preload left behind")
		}
		if prev.Cons.Senders[0].State() != "closed" {
			t.Error("previous consumer is still active")
		}
		select {
		case <-conn.done:
			t.Error("producer stopped during pending replacement")
		default:
		}

		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		next := GetPreloads()["camera"]
		if next == nil || next == prev || next.Query != "video=h264" || len(s.consumers) != 1 || s.consumers[0] != next.Cons {
			t.Fatal("pending replacement was not registered")
		}
		if s.producers[0].conn != conn || !s.producers[0].started() {
			t.Fatal("producer was restarted during replacement")
		}

		if err := DelPreload("camera"); err != nil {
			t.Fatal(err)
		}
		if GetPreloads()["camera"] != nil || len(s.consumers) != 0 || s.producers[0].conn != nil {
			t.Fatal("preload or producer left behind")
		}
		select {
		case <-conn.done:
		default:
			t.Fatal("producer was not stopped")
		}
	})
}
