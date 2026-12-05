package streams

import (
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

// videoProducer has only a video media and runs until it is stopped
type videoProducer struct {
	core.Connection
	done chan struct{}
}

func (p *videoProducer) GetMedias() []*core.Media {
	return []*core.Media{{
		Kind:      core.KindVideo,
		Direction: core.DirectionRecvonly,
		Codecs:    []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
	}}
}

func (p *videoProducer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	return core.NewReceiver(media, codec), nil
}

func (p *videoProducer) Start() error {
	<-p.done
	return nil
}

func (p *videoProducer) Stop() error {
	close(p.done)
	return nil
}

func newPreloadStream(t *testing.T, name string) *Stream {
	HandleFunc("preloadtest", func(url string) (core.Producer, error) {
		return &videoProducer{done: make(chan struct{})}, nil
	})
	stream, err := New(name, "preloadtest://camera")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = DelPreload(name)
		Delete(name)
	})
	return stream
}

func hasConsumer(stream *Stream, cons core.Consumer) bool {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	return slices.Contains(stream.consumers, cons)
}

func TestAddPreloadReplace(t *testing.T) {
	const name = "preload_replace"
	stream := newPreloadStream(t, name)

	require.NoError(t, AddPreload(name, "video"))
	old := GetPreloads()[name]

	require.NoError(t, AddPreload(name, "video=h264"))

	p := GetPreloads()[name]
	require.Equal(t, "video=h264", p.Query)
	require.True(t, hasConsumer(stream, p.Cons))
	require.False(t, hasConsumer(stream, old.Cons))
}

func TestAddPreloadFailedReplace(t *testing.T) {
	const name = "preload_failed_replace"
	stream := newPreloadStream(t, name)

	require.NoError(t, AddPreload(name, "video"))
	old := GetPreloads()[name]

	// the source has no audio, so the new preload fails
	require.Error(t, AddPreload(name, "audio"))

	// the old preload is still listed and still attached to the stream
	p := GetPreloads()[name]
	require.NotNil(t, p)
	require.Same(t, old.Cons, p.Cons)
	require.True(t, hasConsumer(stream, old.Cons))
}

func TestDelPreloadAfterFailedReplace(t *testing.T) {
	const name = "preload_del_after_failed_replace"
	newPreloadStream(t, name)

	require.NoError(t, AddPreload(name, "video"))
	require.Error(t, AddPreload(name, "audio"))

	// DELETE /api/preload must still work, or the config entry can't be removed
	require.NoError(t, DelPreload(name))
	require.NotContains(t, GetPreloads(), name)
}
