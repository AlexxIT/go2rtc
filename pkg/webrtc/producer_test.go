package webrtc

import (
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/webrtc/v4"
)

func TestGetTrackReusesReceiverForCompatibleCodec(t *testing.T) {
	media := &core.Media{
		Kind:      core.KindVideo,
		Direction: core.DirectionRecvonly,
	}
	firstCodec := &core.Codec{
		Name:        core.CodecH264,
		ClockRate:   90000,
		PayloadType: 96,
		FmtpLine:    "packetization-mode=1;profile-level-id=42e01f",
	}
	transmittedCodec := &core.Codec{
		Name:        core.CodecH264,
		ClockRate:   90000,
		PayloadType: 98,
		FmtpLine:    "packetization-mode=1;profile-level-id=64001f",
	}
	media.Codecs = []*core.Codec{firstCodec, transmittedCodec}

	conn := &Conn{Mode: core.ModeActiveProducer}

	receiver, err := conn.GetTrack(media, firstCodec)
	if err != nil {
		t.Fatal(err)
	}

	reused, err := conn.GetTrack(media, transmittedCodec)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := receiver, reused; got != want {
		t.Fatalf("reused = %v, want %v", got, want)
	}
	if got := len(conn.Receivers); got != 1 {
		t.Fatalf("len(conn.Receivers) = %v, want %v", got, 1)
	}
	if want, got := transmittedCodec, conn.Receivers[0].Codec; got != want {
		t.Fatalf("conn.Receivers[0].Codec = %v, want %v", got, want)
	}
}

func TestGetTrackCreatesReceiverForIncompatibleCodec(t *testing.T) {
	media := &core.Media{
		Kind:      core.KindVideo,
		Direction: core.DirectionRecvonly,
	}
	h264 := &core.Codec{
		Name:      core.CodecH264,
		ClockRate: 90000,
	}
	vp8 := &core.Codec{
		Name:      core.CodecVP8,
		ClockRate: 90000,
	}
	media.Codecs = []*core.Codec{h264, vp8}

	conn := &Conn{Mode: core.ModeActiveProducer}

	first, err := conn.GetTrack(media, h264)
	if err != nil {
		t.Fatal(err)
	}

	second, err := conn.GetTrack(media, vp8)
	if err != nil {
		t.Fatal(err)
	}

	if want, got := first, second; got == want {
		t.Fatalf("second = %v, want different from %v", got, want)
	}
	if got := len(conn.Receivers); got != 2 {
		t.Fatalf("len(conn.Receivers) = %v, want %v", got, 2)
	}
	if want, got := vp8, conn.Receivers[1].Codec; got != want {
		t.Fatalf("conn.Receivers[1].Codec = %v, want %v", got, want)
	}
}

func TestGetTrackConcurrent(t *testing.T) {
	media := &core.Media{
		Kind:      core.KindVideo,
		Direction: core.DirectionRecvonly,
	}

	codecs := []*core.Codec{
		{
			Name:        core.CodecH264,
			ClockRate:   90000,
			PayloadType: 96,
			FmtpLine:    "packetization-mode=1;profile-level-id=42e01f",
		},
		{
			Name:        core.CodecH264,
			ClockRate:   90000,
			PayloadType: 98,
			FmtpLine:    "packetization-mode=1;profile-level-id=64001f",
		},
	}
	media.Codecs = codecs

	for _, mode := range []core.Mode{
		core.ModeActiveProducer,
		core.ModePassiveProducer,
	} {
		conn := &Conn{Mode: mode}

		const workers = 100

		tracks := make([]*core.Receiver, workers)
		errs := make([]error, workers)

		start := make(chan struct{})
		var wg sync.WaitGroup

		// Call GetTrack concurrently with different compatible codecs.
		wg.Add(workers)
		for i := range workers {
			go func() {
				defer wg.Done()
				<-start

				tracks[i], errs[i] = conn.GetTrack(media, codecs[i%2])
			}()
		}

		close(start)
		wg.Wait()

		// All calls must return the same receiver.
		if got := len(conn.Receivers); got != 1 {
			t.Fatalf("len(conn.Receivers) = %v, want %v", got, 1)
		}

		for i, track := range tracks {
			if err := errs[i]; err != nil {
				t.Fatal(err)
			}
			if want, got := conn.Receivers[0], track; got != want {
				t.Fatalf("track = %v, want %v", got, want)
			}
		}
	}
}

func TestGetTrackRejectsUnsupportedCodec(t *testing.T) {
	c := &Conn{Mode: core.ModePassiveConsumer}
	codec := &core.Codec{Name: "TELEPHONE-EVENT", ClockRate: 8000, PayloadType: 126}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
	if MimeType(codec) != "" {
		t.Fatal("unexpected MIME type")
	}
	if track, err := c.GetTrack(media, codec); err == nil || track != nil || len(c.Receivers) != 0 {
		t.Fatalf("unsupported codec accepted: %v, %v", track, err)
	}
}

func TestStopWhileGetTrack(t *testing.T) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}

	conn := NewConn(pc)
	conn.Mode = core.ModeActiveProducer

	// new media for every call, so every GetTrack appends a new receiver
	getTrack := func() {
		media := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly}
		_, _ = conn.GetTrack(media, &core.Codec{Name: core.CodecH264})
	}
	getTrack()

	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		getTrack()
		close(started)
		for i := 0; i < 2000; i++ {
			getTrack()
		}
	}()

	<-started
	if err := conn.Stop(); err != nil {
		t.Fatal(err)
	}
	<-done
}
