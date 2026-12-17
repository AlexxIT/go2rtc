package exec

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/wav"
)

type outputTestProducer struct {
	core.Connection
	done chan struct{}
}

func (p *outputTestProducer) Start() error {
	if len(p.Receivers) != 0 {
		p.Receivers[0].WriteRTP(&core.Packet{Payload: []byte{1, 2, 3}})
	}
	<-p.done
	return nil
}

func (p *outputTestProducer) Stop() error {
	close(p.done)
	return p.Connection.Stop()
}

func TestOutputAudio(t *testing.T) {
	p := &outputTestProducer{done: make(chan struct{})}
	p.Medias = []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}},
	}}
	streams.HandleFunc("outputtest", func(string) (core.Producer, error) { return p, nil })
	stream := streams.NewStream("outputtest:camera")

	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	done := make(chan error, 1)
	go func() { done <- outputNUT(stream, url.Values{"audio": {""}}, nil, w) }()

	// Bound the read even if the producer fails to write a header.
	timer := time.AfterFunc(5*time.Second, func() { _ = r.Close() })
	defer timer.Stop()

	d, err := nut.NewDemuxer(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Streams) != 1 || d.Streams[0].Tag != "ALAW" {
		t.Fatalf("streams: %+v", d.Streams)
	}
	frame, err := d.ReadFrame()
	if err != nil || !bytes.Equal(frame.Data, []byte{1, 2, 3}) {
		t.Fatalf("frame: %+v, %v", frame, err)
	}

	// The next packet must report the closed output and release the producer.
	_ = r.Close()
	p.Receivers[0].WriteRTP(&core.Packet{Payload: []byte{4, 5, 6}})

	select {
	case err = <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("output did not stop")
	}
}

type outputSpeakerTestProducer struct {
	outputTestProducer
	added chan struct{}
	audio chan []byte
}

func (p *outputSpeakerTestProducer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	sender := core.NewSender(media, codec)
	sender.Handler = func(packet *core.Packet) { p.audio <- packet.Payload }
	sender.HandleRTP(track)
	p.Senders = append(p.Senders, sender)
	close(p.added)
	return nil
}

func TestOutputSpeaker(t *testing.T) {
	p := &outputSpeakerTestProducer{
		outputTestProducer: outputTestProducer{done: make(chan struct{})},
		added:              make(chan struct{}), audio: make(chan []byte, 1),
	}
	p.Medias = []*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}},
		{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}}},
	}
	streams.HandleFunc("outputtest", func(string) (core.Producer, error) { return p, nil })
	stream := streams.NewStream("outputtest:camera")

	r, w := io.Pipe()
	stdin, mic := io.Pipe()
	defer r.Close()
	defer w.Close()
	defer stdin.Close()
	defer mic.Close()

	done := make(chan error, 1)
	go func() { done <- outputNUT(stream, url.Values{"audio": {""}, "speaker": {""}}, stdin, w) }()

	// Bound both directions if either side fails to produce headers.
	timer := time.AfterFunc(5*time.Second, func() {
		_ = r.Close()
		_ = stdin.Close()
	})
	defer timer.Stop()

	d, err := nut.NewDemuxer(r)
	if err != nil {
		t.Fatal(err)
	}
	tags, err := d.ReadMetadata()
	if value, ok := tags["speaker"]; err != nil || !ok || value != "" {
		t.Fatalf("metadata: %v, %v", tags, err)
	}
	if _, err = d.ReadFrame(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-p.added:
		t.Fatal("speaker attached before stdin audio")
	default:
	}

	m, err := nut.NewMuxer(mic, []nut.Stream{{
		Class: 1, Tag: "PSD\x10", TimeBase: nut.TimeBase{Num: 1, Den: 16000},
		SampleRate: 16000, Channels: 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{1, 2, 3, 4}
	if err = m.WriteFrame(nut.Frame{Key: true, Data: data}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-p.audio:
		if !bytes.Equal(got, data) {
			t.Fatalf("speaker audio: %x", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no speaker audio")
	}

	// Closing stdin must not interrupt stdout.
	_ = mic.Close()
	p.Receivers[0].WriteRTP(&core.Packet{Payload: []byte{4, 5, 6}})
	if f, err := d.ReadFrame(); err != nil || !bytes.Equal(f.Data, []byte{4, 5, 6}) {
		t.Fatalf("frame: %+v, %v", f, err)
	}

	_ = r.Close()
	p.Receivers[0].WriteRTP(&core.Packet{Payload: []byte{7, 8, 9}})
	select {
	case err = <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("output did not stop")
	}

	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("camera did not stop")
	}
}

func TestOutputSpeakerOnly(t *testing.T) {
	p := &outputSpeakerTestProducer{
		outputTestProducer: outputTestProducer{done: make(chan struct{})},
		added:              make(chan struct{}), audio: make(chan []byte, 1),
	}
	p.Medias = []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}},
	}}
	streams.HandleFunc("outputtest", func(string) (core.Producer, error) { return p, nil })
	stream := streams.NewStream("outputtest:camera")

	r, w := io.Pipe()
	stdin, mic := io.Pipe()
	defer r.Close()
	defer w.Close()
	defer stdin.Close()
	defer mic.Close()

	done := make(chan error, 1)
	go func() { done <- outputNUT(stream, url.Values{"speaker": {""}}, stdin, w) }()

	timer := time.AfterFunc(5*time.Second, func() {
		_ = r.Close()
		_ = stdin.Close()
	})
	defer timer.Stop()

	// Open reads the container headers; WithBackchannel reads metadata to EOF.
	prod, err := nut.Open(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(prod.GetMedias()) != 0 {
		t.Fatal(prod.GetMedias())
	}
	conn, err := prod.WithBackchannel(mic, "PCML/16000")
	if err != nil {
		t.Fatal(err)
	}
	sink, ok := conn.(*nut.Backchannel)
	if !ok {
		t.Fatalf("speaker: %T", conn)
	}
	defer sink.Stop()
	media := sink.Medias[0]
	codec := media.Codecs[0]
	if codec.Name != core.CodecPCML || codec.ClockRate != 16000 {
		t.Fatal(media)
	}
	select {
	case <-p.added:
		t.Fatal("speaker attached before stdin audio")
	default:
	}

	// Send reverse audio in a normal NUT stream.
	data := []byte{1, 2, 3, 4}
	track := core.NewReceiver(media, codec)
	if err = sink.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}
	track.WriteRTP(&core.Packet{Payload: data})
	sink.Senders[0].Close()
	sink.Senders[0].Wait()
	_ = mic.Close()
	select {
	case got := <-p.audio:
		if !bytes.Equal(got, data) {
			t.Fatalf("speaker audio: %x", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no speaker audio")
	}

	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("speaker-only output did not stop")
	}
}

func TestOutputSpeakerWAV(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}
	p := &outputSpeakerTestProducer{
		outputTestProducer: outputTestProducer{done: make(chan struct{})},
		added:              make(chan struct{}), audio: make(chan []byte, 1),
	}
	p.Medias = []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{codec},
	}}
	streams.HandleFunc("outputtestwav", func(string) (core.Producer, error) { return p, nil })
	stream := streams.NewStream("outputtestwav:camera")

	r, w := io.Pipe()
	stdin, mic := io.Pipe()
	defer r.Close()
	defer w.Close()
	defer stdin.Close()
	defer mic.Close()

	done := make(chan error, 1)
	go func() { done <- outputNUT(stream, url.Values{"speaker": {""}}, stdin, w) }()

	timer := time.AfterFunc(5*time.Second, func() {
		_ = r.Close()
		_ = stdin.Close()
	})
	defer timer.Stop()

	// The stdout announcement is still NUT, regardless of the input format.
	if _, err := io.ReadAll(r); err != nil {
		t.Fatal(err)
	}

	data := bytes.Repeat([]byte{1, 2, 3, 4}, 80)
	if _, err := mic.Write(append(wav.Header(codec), data...)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-p.audio:
		if !bytes.Equal(got, data) {
			t.Fatalf("speaker audio: %x", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no speaker audio")
	}

	_ = mic.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("speaker-only output did not stop")
	}
}
