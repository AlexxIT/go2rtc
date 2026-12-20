package hksv

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func avccFrame(nalType byte, size int) []byte {
	b := make([]byte, 4+size)
	binary.BigEndian.PutUint32(b, uint32(size))
	b[4] = nalType
	return b
}

// A recording starts with the GOP the stream is in when HomeKit activates it,
// not at the next keyframe: the packets that arrived while the consumer was
// pre-started are replayed once it is active.
func TestRecordingStartsAtLastKeyframe(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(zerolog.Nop())

	videoCodec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
	audioCodec := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW}
	vReceiver := core.NewReceiver(c.Medias[0], videoCodec)
	aReceiver := core.NewReceiver(c.Medias[1], audioCodec)
	require.NoError(t, c.AddTrack(c.Medias[0], videoCodec, vReceiver))
	require.NoError(t, c.AddTrack(c.Medias[1], audioCodec, aReceiver))

	// The stream runs while the consumer waits for HomeKit: a keyframe and
	// more P-frames than an AVCC sender buffers.
	ts := uint32(0)
	input := func(nalType byte) {
		p := &core.Packet{Payload: avccFrame(nalType, 100)}
		p.Timestamp = ts
		ts += 3000
		vReceiver.Input(p)
	}
	input(0x65)
	for i := 0; i < 100; i++ {
		input(0x41)
	}

	fragments := make(chan int, 4)
	go func() {
		for {
			msg, err := ctrl.ReadMessage()
			if err != nil {
				return
			}
			packets := msg.Body["packets"].([]any)
			meta := packets[0].(map[string]any)["metadata"].(map[string]any)
			if meta["dataType"] == "mediaFragment" {
				fragments <- len(packets[0].(map[string]any)["data"].([]byte))
			}
		}
	}()

	require.NoError(t, c.Activate(acc, 1))
	input(0x65) // the next keyframe closes the replayed GOP

	select {
	case size := <-fragments:
		require.Greater(t, size, 101*104, "the fragment holds the whole replayed GOP")
	case <-time.After(2 * time.Second):
		t.Fatal("no fragment: the recording waited for the next keyframe")
	}
	_ = c.Stop()
}
