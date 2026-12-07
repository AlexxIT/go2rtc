package streams

import (
	"errors"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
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

	require.NotPanics(t, func() {
		require.Error(t, stream.AddConsumer(cons))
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
