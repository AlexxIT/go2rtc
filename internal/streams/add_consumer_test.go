package streams

import (
	"errors"
	"net/url"
	"testing"
	"testing/synctest"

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

func TestFormatError(t *testing.T) {
	h264 := &core.Codec{Name: core.CodecH264}
	h265 := &core.Codec{Name: core.CodecH265}

	prodMedias := []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{h265}},
	}
	consMedias := []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionSendonly, Codecs: []*core.Codec{h264}},
	}
	dialErr := errors.New("dial failed")

	tests := []struct {
		name       string
		prodMedias []*core.Media
		prodErrors []error
		expected   string
	}{
		{
			name:       "dial error only",
			prodErrors: []error{dialErr},
			expected:   "streams: dial failed",
		},
		{
			name:       "codecs not matched only",
			prodMedias: prodMedias,
			prodErrors: []error{nil},
			expected:   "streams: codecs not matched: video:H265 => video:H264",
		},
		{
			name:       "codecs not matched and dial error",
			prodMedias: prodMedias,
			prodErrors: []error{nil, dialErr},
			expected:   "streams: codecs not matched: video:H265 => video:H264; dial failed",
		},
		{
			name:       "unknown",
			prodErrors: []error{nil},
			expected:   "streams: unknown error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := formatError(consMedias, tt.prodMedias, tt.prodErrors)
			require.EqualError(t, err, tt.expected)
		})
	}
}
