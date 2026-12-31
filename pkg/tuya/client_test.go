package tuya

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// Tuya HEVC cameras stamp 16kHz mic audio with an 8kHz clock, so reclockPCM
// rebuilds the timestamp from the payload size. Non-PCM codecs pass through.
func TestReclockPCM(t *testing.T) {
	pcml := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}

	var got []uint32
	handler := reclockPCM(pcml, func(p *rtp.Packet) { got = append(got, p.Timestamp) })

	// camera sends 640-byte frames (320 samples) stamped 160 ticks apart
	for i := 0; i < 3; i++ {
		handler(&rtp.Packet{
			Header:  rtp.Header{Timestamp: uint32(1000 + i*160)},
			Payload: make([]byte, 640),
		})
	}

	want := []uint32{1000, 1320, 1640}
	if !slices.Equal(got, want) {
		t.Errorf("PCM timestamps = %v, want %v", got, want)
	}

	// AAC has no fixed bytes per frame, timestamps must pass through untouched
	var raw []uint32
	aac := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1}
	handler = reclockPCM(aac, func(p *rtp.Packet) { raw = append(raw, p.Timestamp) })
	for i := 0; i < 3; i++ {
		handler(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i * 160)}, Payload: []byte{1, 2, 3}})
	}
	if want := []uint32{0, 160, 320}; !slices.Equal(raw, want) {
		t.Errorf("AAC timestamps = %v, want %v", raw, want)
	}
}

func TestWaitConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var client Client
		// A late disconnect must not be the only way out of a stalled handshake.
		time.AfterFunc(time.Minute, func() { client.connected.Done(errors.New("disconnected")) })

		start := time.Now()
		err := client.waitConnected()
		if err == nil || err.Error() != "connection timeout" {
			t.Fatalf("got %v, want connection timeout", err)
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Fatalf("waited %v, want 30s", elapsed)
		}
	})
}

func TestWaitConnectedResult(t *testing.T) {
	for _, want := range []error{nil, errors.New("disconnected")} {
		synctest.Test(t, func(t *testing.T) {
			var client Client
			time.AfterFunc(time.Second, func() { client.connected.Done(want) })
			if err := client.waitConnected(); err != want {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}
