package ffmpeg

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/pion/rtp"
)

type pipeTestProducer struct {
	core.Connection
}

func (*pipeTestProducer) Start() error { return nil }

func TestPipe(t *testing.T) {
	if os.Getenv("GO2RTC_TEST_FFMPEG") != "1" {
		t.Skip("set GO2RTC_TEST_FFMPEG=1 to run FFmpeg tests")
	}

	format.Register(nut.Signature, func(rd core.PeekReader) (core.Producer, error) {
		return nut.Open(rd)
	})

	const name = "test-nut-pipe-audio"
	stream, err := streams.New(name)
	if err != nil {
		t.Fatal(err)
	}
	defer streams.Delete(name)

	// Use a live external producer, not an RTSP server or a fixture file.
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: core.PayloadTypeRAW}
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
	camera := &pipeTestProducer{}
	camera.Medias = []*core.Media{media}
	receiver, err := camera.GetTrack(media, codec)
	if err != nil {
		t.Fatal(err)
	}
	stream.AddProducer(camera)
	defer stream.RemoveProducer(camera)

	// FFmpeg needs input during probing, before newProducer returns.
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()

		payload := bytes.Repeat([]byte{0xd5}, 160)
		var ts uint32
		for {
			select {
			case <-ticker.C:
				receiver.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: ts}, Payload: payload})
				ts += 160
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()

	// Exercise a real nested FFmpeg producer, not just argument parsing.
	streams.HandleFunc("ffmpeg", newProducer)
	const child = name + "-child"
	if _, err = streams.New(child, "ffmpeg:"+name+"#audio=pcma"); err != nil {
		t.Fatal(err)
	}
	defer streams.Delete(child)

	prod, err := newProducer("ffmpeg:" + child + "#audio=pcmu")
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	medias := prod.GetMedias()
	if len(medias) != 1 || len(medias[0].Codecs) != 1 {
		t.Fatalf("output medias: %v", medias)
	}
	output := medias[0].Codecs[0]
	if output.Name != core.CodecPCMU || output.ClockRate != 8000 {
		t.Fatalf("output codec: %v", output)
	}

	track, err := prod.GetTrack(medias[0], output)
	if err != nil {
		t.Fatal(err)
	}
	packets := make(chan struct{}, 1)
	sender := core.NewSender(medias[0], output)
	sender.Handler = func(packet *rtp.Packet) {
		if len(packet.Payload) != 0 {
			select {
			case packets <- struct{}{}:
			default:
			}
		}
	}
	sender.HandleRTP(track)
	defer func() {
		sender.Close()
		sender.Wait()
	}()

	finished := make(chan error, 1)
	go func() { finished <- prod.Start() }()

	select {
	case <-packets:
	case err := <-finished:
		t.Fatalf("FFmpeg ended before producing audio: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no audio from FFmpeg")
	}

	if err = prod.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("FFmpeg did not stop")
	}

	// Input removal runs independently of Stop, like RTSP disconnect.
	deadline := time.Now().Add(5 * time.Second)
	for len(receiver.Senders()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("NUT input still attached after process exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A compatible audio track must not hide an unsupported video track.
// Probe failure must also detach the already registered audio sender.
func TestPipeUnsupported(t *testing.T) {
	if os.Getenv("GO2RTC_TEST_FFMPEG") != "1" {
		t.Skip("set GO2RTC_TEST_FFMPEG=1 to run FFmpeg tests")
	}

	const name = "test-nut-pipe-unsupported"
	stream, err := streams.New(name)
	if err != nil {
		t.Fatal(err)
	}
	defer streams.Delete(name)

	camera := &pipeTestProducer{}
	for _, codec := range []*core.Codec{
		{Name: core.CodecVP8, ClockRate: 90000},
		{Name: core.CodecPCMA, ClockRate: 8000},
	} {
		media := &core.Media{Kind: codec.Kind(), Direction: core.DirectionRecvonly, Codecs: []*core.Codec{codec}}
		camera.Medias = append(camera.Medias, media)
		if _, err = camera.GetTrack(media, codec); err != nil {
			t.Fatal(err)
		}
	}
	stream.AddProducer(camera)
	defer stream.RemoveProducer(camera)

	prod, err := newProducer("ffmpeg:" + name)
	if prod != nil {
		_ = prod.Stop()
		t.Fatal("NUT accepted only part of the input")
	}
	if err == nil || !strings.Contains(err.Error(), "nut: invalid input codec VP8") {
		t.Fatalf("error = %v, want unsupported NUT input", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for len(camera.Receivers[1].Senders()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("partial NUT input still attached after probe failure")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
