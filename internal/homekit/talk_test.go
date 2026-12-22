package homekit

import (
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

func TestTalkProducerTimestamp(t *testing.T) {
	p := newTalkProducer()

	// no reader yet: packet is dropped without panic
	p.write(&rtp.Packet{Header: rtp.Header{Timestamp: 320}, Payload: []byte{1}})

	media := p.Medias[0]
	r, err := p.GetTrack(media, media.Codecs[0])
	require.NoError(t, err)

	var got []uint32
	r.Input = func(packet *core.Packet) { got = append(got, packet.Timestamp) }

	in := &rtp.Packet{Header: rtp.Header{Timestamp: 320}, Payload: []byte{1, 2}}
	p.write(in)
	p.write(&rtp.Packet{Header: rtp.Header{Timestamp: 640}, Payload: []byte{3}})

	require.Equal(t, []uint32{960, 1920}, got)
	require.Equal(t, uint32(320), in.Timestamp, "input packet must not change")
	require.Equal(t, 3, p.Recv)

	require.NoError(t, p.Stop())
	require.NoError(t, p.Start()) // returns once stopped
}

func TestTalkRelayStartStop(t *testing.T) {
	old := talkIdle
	talkIdle = 100 * time.Millisecond
	defer func() { talkIdle = old }()

	stream, err := streams.New("talk_relay_test")
	require.NoError(t, err)
	defer streams.Delete("talk_relay_test")

	var mu sync.Mutex
	var posts []string
	relay := newTalkRelay("test", "talk_relay_test", "http://127.0.0.1:1/x")
	relay.post = func(url string) { mu.Lock(); posts = append(posts, url); mu.Unlock() }

	for i := 0; i < 5; i++ {
		relay.write(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i * 320)}, Payload: []byte{1}})
		time.Sleep(20 * time.Millisecond)
	}

	relay.mu.Lock()
	require.NotNil(t, relay.prod)
	require.Equal(t, 5, relay.packets)
	relay.mu.Unlock()
	require.Equal(t, []string{"external"}, stream.Sources(), "producer attached while talking")

	time.Sleep(250 * time.Millisecond)
	require.Len(t, stream.Sources(), 0, "producer removed after talk")

	relay.mu.Lock()
	require.Nil(t, relay.prod, "idle timer must stop the talk")
	relay.mu.Unlock()

	mu.Lock()
	require.Equal(t, []string{"http://127.0.0.1:1/x"}, posts)
	mu.Unlock()

	// a new burst starts a new session and posts again
	relay.write(&rtp.Packet{Payload: []byte{1}})
	time.Sleep(250 * time.Millisecond)
	mu.Lock()
	require.Len(t, posts, 2)
	mu.Unlock()
}

func TestTalkRelayMissingStream(t *testing.T) {
	relay := newTalkRelay("test", "no_such_stream", "")
	relay.write(&rtp.Packet{Payload: []byte{1}})
	require.Nil(t, relay.prod)
}

func TestConfigNumber(t *testing.T) {
	require.Equal(t, "1", configNumber(false, false, false))
	require.Equal(t, "2", configNumber(true, false, false))
	require.Equal(t, "8", configNumber(true, true, true))
}
