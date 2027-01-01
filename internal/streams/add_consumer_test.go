package streams

import (
	"errors"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
)

type testProducer struct {
	core.Connection
	onGetMedias func()
}

func (p *testProducer) GetMedias() []*core.Media {
	if p.onGetMedias != nil {
		p.onGetMedias()
		p.onGetMedias = nil
	}
	return nil
}

func (p *testProducer) Start() error {
	return nil
}

type testConsumer struct {
	core.Connection
}

func (c *testConsumer) AddTrack(*core.Media, *core.Codec, *core.Receiver) error {
	return nil
}

func TestAddConsumerProducerAddedConcurrently(t *testing.T) {
	stream := NewStream(nil)

	// A producer (e.g. an RTSP publisher) is added to the stream while
	// AddConsumer is still matching the consumer medias.
	stream.AddProducer(&testProducer{onGetMedias: func() {
		stream.AddProducer(&testProducer{})
	}})

	cons := &testConsumer{}
	cons.Medias = []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionSendonly},
		{Kind: core.KindAudio, Direction: core.DirectionSendonly},
	}

	if err := stream.AddConsumer(cons); err == nil {
		t.Fatal("AddConsumer succeeded without a matching producer")
	}
}

type backchannelTestProducer struct {
	core.Connection
	done chan struct{}
}

func (p *backchannelTestProducer) Start() error {
	<-p.done
	return nil
}

func (p *backchannelTestProducer) Stop() error {
	close(p.done)
	return p.Connection.Stop()
}

func (p *backchannelTestProducer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	sender := core.NewSender(media, codec)
	sender.Handler = func(*core.Packet) {}
	sender.HandleRTP(track)
	p.Senders = append(p.Senders, sender)
	return nil
}

func TestMicrophoneProbe(t *testing.T) {
	resetTestStreams(t)

	synctest.Test(t, func(t *testing.T) {
		cam := &backchannelTestProducer{done: make(chan struct{})}
		cam.Medias = []*core.Media{
			{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}}},
			{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}},
		}
		HandleFunc("backchanneltest", func(string) (core.Producer, error) { return cam, nil })
		s := NewStream("backchanneltest:camera")
		viewer := probe.Create("preload", url.Values{"video": {""}})
		if err := s.AddConsumer(viewer); err != nil {
			t.Fatal(err)
		}
		defer s.RemoveConsumer(viewer)

		for _, name := range []string{"probe", "preload"} {
			for _, query := range []url.Values{
				{"video": {"all"}, "microphone": {""}},
				{"microphone": {""}},
			} {
				cons := probe.Create(name, query)
				if err := s.AddConsumer(cons); err != nil {
					t.Fatal(err)
				}
				s.RemoveConsumer(cons)
				if len(cam.Senders) != 0 || len(s.producers[0].senders) != 0 {
					t.Fatalf("%s opened a backchannel", name)
				}
				if s.producers[0].conn != cam || !s.producers[0].started() {
					t.Fatalf("%s interrupted the producer", name)
				}
			}
		}

		// A regular two-way audio consumer must still bind the backchannel.
		cons := &backchannelTestProducer{done: make(chan struct{})}
		cons.Medias = []*core.Media{
			{Kind: core.KindVideo, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}}},
			{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}},
		}
		if err := s.AddConsumer(cons); err != nil {
			t.Fatal(err)
		}
		defer s.RemoveConsumer(cons)
		if len(cam.Senders) != 1 || len(s.producers[0].senders) != 1 {
			t.Fatal("consumer did not set up a backchannel")
		}
		if len(cons.Receivers) != 1 || len(cons.Receivers[0].Senders()) != 1 {
			t.Fatal("consumer microphone is not connected")
		}
	})
}

func TestAddConsumerForProducer(t *testing.T) {
	resetTestStreams(t)

	cam := &backchannelTestProducer{done: make(chan struct{})}
	cam.Medias = []*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}},
	}
	HandleFunc("nested", func(source string) (core.Producer, error) {
		if source != "nested:camera" {
			return nil, errors.New("unexpected recursive dial")
		}
		return cam, nil
	})
	s := NewStream([]string{"nested:camera", "nested:ffmpeg"})
	p := s.producers[1]
	cons := probe.Create("nut", url.Values{"audio": {""}})
	cons.SetSource("nested:ffmpeg")

	// Reconnect holds the outer producer lock without a pending consumer.
	// Attaching its input must not try to stop the outer producer inline.
	p.mu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- s.AddConsumerForProducer(cons, nil)
	}()

	select {
	case err := <-done:
		p.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		p.mu.Unlock()
		t.Fatal("nested consumer blocked on producer lock")
	}
	if len(cons.Senders) != 1 {
		s.RemoveConsumer(cons)
		t.Fatal("input track not attached")
	}

	// The input is removed by a goroutine independent of the output
	// producer. It can wait for producer locks without blocking reconnect.
	s.RemoveConsumer(cons)
	_, consumers := s.snapshot()
	if len(consumers) != 0 || cons.Senders[0].State() != "closed" {
		t.Fatal("input not detached")
	}
}

type keyframeTestConsumer struct {
	core.Connection
	deferred []*core.Media
}

func (c *keyframeTestConsumer) AddTrack(*core.Media, *core.Codec, *core.Receiver) error {
	return nil
}

func (c *keyframeTestConsumer) DeferKeyframe(media *core.Media, _ *core.Receiver) {
	c.deferred = append(c.deferred, media)
}

// A consumer with DeferKeyframe gets the keyframe request for a running
// source instead of the source. A cold start requests no keyframe.
func TestAddConsumerDeferKeyframe(t *testing.T) {
	for _, started := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96}
			media := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
			track := core.NewReceiver(media, codec)
			var requests atomic.Int32
			track.OnKeyframe(func() { requests.Add(1) })

			cam := &backchannelTestProducer{done: make(chan struct{})}
			cam.Medias = []*core.Media{media}
			cam.Receivers = []*core.Receiver{track}

			prod := &Producer{conn: cam, url: "test", state: stateMedias}
			if started {
				prod.state = stateStart
			}
			s := NewStream(nil)
			s.producers = []*Producer{prod}

			cons := &keyframeTestConsumer{}
			cons.Medias = []*core.Media{{Kind: core.KindVideo, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecH264}}}}
			if err := s.AddConsumer(cons); err != nil {
				t.Fatal(err)
			}
			s.RemoveConsumer(cons)

			synctest.Wait()
			if got := requests.Load(); got != 0 {
				t.Fatalf("started=%v: source keyframe requests = %d, want 0", started, got)
			}
			want := 0
			if started {
				want = 1
			}
			if got := len(cons.deferred); got != want {
				t.Fatalf("started=%v: deferred keyframes = %d, want %d", started, got, want)
			}
		})
	}
}
