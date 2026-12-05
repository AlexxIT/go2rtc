package ffmpeg

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestPresetCodec(t *testing.T) {
	tests := []struct {
		preset string
		expect *core.Codec
	}{
		{"opus", &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}},
		{"opus/16000", &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}},
		{"pcma", &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}},
		{"pcmu/16000", &core.Codec{Name: core.CodecPCMU, ClockRate: 16000}},
		{"pcm/48000", &core.Codec{Name: core.CodecPCM, ClockRate: 48000}},
		{"pcml/44100", &core.Codec{Name: core.CodecPCML, ClockRate: 44100}},
		{"aac/16000", nil},  // FFmpeg sends ADTS, not RTP
		{"aac", nil},        // keeps source sample rate
		{"mp3", nil},        // unknown output params
		{"h264", nil},       // not audio
		{"pcma/22050", nil}, // no preset
	}
	for _, test := range tests {
		t.Run(test.preset, func(t *testing.T) {
			require.Equal(t, test.expect, presetCodec(test.preset))
		})
	}

	// preset from the config (changed or new) can have any output codec
	old := defaults["pcma"]
	defer func() { defaults["pcma"] = old; delete(defaults, "pcma/22050") }()

	defaults["pcma"] = "-c:a pcm_alaw -ar:a 16000 -ac:a 1"
	require.Nil(t, presetCodec("pcma"))

	defaults["pcma/22050"] = "-c:a pcm_alaw -ar:a 22050 -ac:a 1"
	require.Nil(t, presetCodec("pcma/22050"))
}

func TestNewProducerPreset(t *testing.T) {
	prod, err := NewProducer("ffmpeg:camera1#audio=opus#query=log_level=debug")
	require.NoError(t, err)

	medias := prod.GetMedias()
	require.Equal(t, []*core.Codec{{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}}, medias[0].Codecs)

	// streams API clients (ex. Home Assistant) expect url for every producer
	b, err := json.Marshal(prod)
	require.NoError(t, err)
	require.Contains(t, string(b), `"url":"ffmpeg:camera1#audio=opus#query=log_level=debug"`)

	_, err = NewProducer("ffmpeg:camera1#audio=aac")
	require.Error(t, err)
}

type testProducer struct {
	core.Connection
	done chan struct{}
}

func (p *testProducer) Start() error {
	<-p.done
	return nil
}

func (p *testProducer) Stop() error {
	close(p.done)
	return nil
}

func (p *testProducer) stopped() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type testConsumer struct {
	core.Connection
}

func (c *testConsumer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	c.Senders = append(c.Senders, core.NewSender(media, codec).WithParent(track))
	return nil
}

func TestIsLazyAudio(t *testing.T) {
	streams.HandleFunc("ffmpeg", NewProducer) // bypass HasProducer
	streams.HandleFunc("test", func(url string) (core.Producer, error) {
		prod := &testProducer{done: make(chan struct{})}
		prod.Medias = []*core.Media{
			{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecH264}}},
		}
		if url == "test:audio" {
			prod.Medias = append(prod.Medias, &core.Media{
				Kind: core.KindAudio, Direction: core.DirectionRecvonly,
				Codecs: []*core.Codec{{Name: core.CodecAAC, ClockRate: 16000}},
			})
		}
		return prod, nil
	})

	dial := func(name, source string) {
		stream, err := streams.New(name, source, "ffmpeg:"+name+"#audio=opus")
		require.NoError(t, err)

		cons := &testConsumer{}
		cons.Medias = []*core.Media{
			{Kind: core.KindVideo, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecH264}}},
		}
		require.NoError(t, stream.AddConsumer(cons))
		t.Cleanup(func() { stream.RemoveConsumer(cons) })
	}

	// source not dialed yet
	_, err := streams.New("lazy_none", "test:audio")
	require.NoError(t, err)
	require.False(t, isLazyAudio("ffmpeg:lazy_none#audio=opus"))

	dial("lazy_audio", "test:audio")
	require.True(t, isLazyAudio("ffmpeg:lazy_audio#audio=opus"))
	require.True(t, isLazyAudio("ffmpeg:lazy_audio#audio=pcma#query=log_level=debug"))
	require.False(t, isLazyAudio("ffmpeg:lazy_audio#audio=aac"))
	require.False(t, isLazyAudio("ffmpeg:lazy_audio#audio=aac/16000"))
	require.False(t, isLazyAudio("ffmpeg:lazy_audio#video=h264#audio=opus"))
	require.False(t, isLazyAudio("ffmpeg:lazy_audio#audio=opus#raw=-ar 22050"))
	require.False(t, isLazyAudio("ffmpeg:lazy_audio"))

	dial("lazy_video", "test:video")
	require.False(t, isLazyAudio("ffmpeg:lazy_video#audio=opus"))

	require.False(t, isLazyAudio("ffmpeg:rtsp://example.com/stream#audio=opus"))

	// source from the redirect (ex. echo or expr) - producer url differs from FFmpeg url,
	// so the stream is checked while this producer holds its own lock
	streams.RedirectFunc("redirect", func(url string) (string, error) {
		if url = "ffmpeg:" + url[9:]; isLazyAudio(url) {
			return url, nil
		}
		return "", errors.New("not lazy")
	})

	stream, err := streams.New("lazy_redirect", "test:video", "redirect:lazy_redirect#audio=opus")
	require.NoError(t, err)

	cons := &testConsumer{}
	cons.Medias = []*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecOpus}}},
	}

	done := make(chan error, 1)
	go func() { done <- stream.AddConsumer(cons) }()

	select {
	case err = <-done:
		require.Error(t, err) // stream without audio
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock")
	}
}

func newTestLazy(t *testing.T) *Producer {
	prod, err := NewProducer("ffmpeg:camera1#audio=opus")
	require.NoError(t, err)

	media := prod.GetMedias()[0]
	_, err = prod.GetTrack(media, media.Codecs[0])
	require.NoError(t, err)

	return prod.(*Producer)
}

func newTestFFmpeg(codec *core.Codec) *testProducer {
	prod := &testProducer{done: make(chan struct{})}
	prod.Medias = []*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}},
	}
	return prod
}

func TestProducerAttach(t *testing.T) {
	lazy := newTestLazy(t)
	ffmpeg := newTestFFmpeg(&core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2})
	require.NoError(t, lazy.attach(ffmpeg))

	// packets from FFmpeg should go to the receiver, that consumers already have
	ffmpeg.Receivers[0].Input(&core.Packet{})
	require.Equal(t, 1, lazy.Receivers[0].Packets)

	require.NoError(t, lazy.Stop())
	require.True(t, ffmpeg.stopped())
}

func TestProducerStop(t *testing.T) {
	var calls int
	var ffmpeg *testProducer
	codec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}

	start := make(chan struct{}, 1)
	release := make(chan struct{})

	// FFmpeg, that publishes the stream only after the release
	streams.HandleFunc("exec", func(string) (core.Producer, error) {
		calls++
		start <- struct{}{}
		<-release
		ffmpeg = newTestFFmpeg(codec)
		return ffmpeg, nil
	})

	// 1. Stop before the start - FFmpeg should not run
	lazy := newTestLazy(t)
	require.NoError(t, lazy.Stop())
	require.ErrorIs(t, lazy.Start(), errStopped)
	require.Zero(t, calls)

	// 2. Stop while FFmpeg is starting - FFmpeg should be stopped
	lazy = newTestLazy(t)

	done := make(chan error, 1)
	go func() { done <- lazy.Start() }()

	<-start
	require.NoError(t, lazy.Stop())
	close(release)

	require.ErrorIs(t, <-done, errStopped)
	require.True(t, ffmpeg.stopped())

	// 3. FFmpeg with unexpected output codec should be stopped
	codec = &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}
	lazy = newTestLazy(t)
	require.ErrorContains(t, lazy.Start(), "unexpected output codec: PCMA/8000/1")
	require.True(t, ffmpeg.stopped())
}
