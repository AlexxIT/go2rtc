package streams

import (
	"net/url"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
)

// playTestProducer works until the stop, like a live source or a camera.
type playTestProducer struct {
	core.Connection
	done chan struct{}
	stop func()
}

func newPlayTestProducer(medias ...*core.Media) *playTestProducer {
	p := &playTestProducer{done: make(chan struct{})}
	p.Medias = medias
	p.stop = sync.OnceFunc(func() { close(p.done) })
	return p
}

func (p *playTestProducer) Start() error {
	<-p.done
	return nil
}

func (p *playTestProducer) Stop() error {
	p.stop()
	return p.Connection.Stop()
}

func (p *playTestProducer) stopped() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type playTestCamera struct {
	*playTestProducer
}

func (c *playTestCamera) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	sender := core.NewSender(media, codec)
	sender.Handler = func(*core.Packet) {}
	sender.HandleRTP(track)
	c.Senders = append(c.Senders, sender)
	return nil
}

func TestPlay(t *testing.T) {
	resetTestStreams(t)

	video := &core.Codec{Name: core.CodecH264, ClockRate: 90000}
	audio := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}

	var cam *playTestCamera
	HandleFunc("playtest", func(string) (core.Producer, error) {
		cam = &playTestCamera{newPlayTestProducer(
			&core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{video}},
			&core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{audio}},
		)}
		return cam, nil
	})

	for name, test := range map[string]func(t *testing.T, s *Stream, viewer core.Consumer, clip *playTestProducer){
		"viewers": func(t *testing.T, s *Stream, _ core.Consumer, clip *playTestProducer) {
			other := probe.Create("preload", url.Values{"video": {""}})
			if err := s.AddConsumer(other); err != nil {
				t.Fatal(err)
			}
			if clip.stopped() {
				t.Fatal("new viewer stopped the clip")
			}
			s.RemoveConsumer(other)
			if clip.stopped() {
				t.Fatal("closed viewer stopped the clip")
			}
			clip.stop() // end of the file
		},
		"interrupt": func(t *testing.T, s *Stream, _ core.Consumer, clip *playTestProducer) {
			next := newPlayTestProducer(clip.Medias...)
			if err := s.Play(next); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if !clip.stopped() || next.stopped() || len(s.producers) != 2 {
				t.Fatal("new clip should replace the previous one")
			}
			next.stop()
		},
		"empty source": func(t *testing.T, s *Stream, _ core.Consumer, _ *playTestProducer) {
			if err := s.Play(""); err != nil {
				t.Fatal(err)
			}
		},
		"camera closed": func(t *testing.T, s *Stream, viewer core.Consumer, _ *playTestProducer) {
			s.RemoveConsumer(viewer)
			if !cam.stopped() {
				t.Fatal("camera without viewers should be stopped")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := NewStream("playtest:camera")
				viewer := probe.Create("preload", url.Values{"video": {""}})
				if err := s.AddConsumer(viewer); err != nil {
					t.Fatal(err)
				}
				defer s.RemoveConsumer(viewer)

				clip := newPlayTestProducer(
					&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{audio}},
				)
				if err := s.Play(clip); err != nil {
					t.Fatal(err)
				}
				defer clip.stop()

				test(t, s, viewer, clip)

				synctest.Wait()
				if !clip.stopped() {
					t.Fatal("clip is not stopped")
				}
				if len(s.producers) != 1 {
					t.Fatalf("%d producers, want only the camera", len(s.producers))
				}
			})
		})
	}
}
