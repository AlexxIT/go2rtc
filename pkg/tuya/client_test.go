package tuya

import (
	"slices"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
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

// A client used only for talk has no receivers. Start must keep running until
// the connection closes, otherwise the stream dials a second camera session.
func TestStartWithoutReceivers(t *testing.T) {
	api, err := webrtc.NewAPI()
	if err != nil {
		t.Fatal(err)
	}

	pc, err := api.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatal(err)
	}

	c := &Client{conn: webrtc.NewConn(pc)}

	done := make(chan error, 1)
	go func() { done <- c.Start() }()

	select {
	case err := <-done:
		t.Fatalf("Start returned %v on an open connection", err)
	case <-time.After(100 * time.Millisecond):
	}

	_ = c.Stop()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start = %v after Stop, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after Stop")
	}
}
