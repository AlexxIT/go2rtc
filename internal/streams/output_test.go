package streams

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func TestOutputMedias(t *testing.T) {
	for _, tt := range []struct {
		query  string
		kinds  []string
		codecs []string
	}{
		{"", nil, nil},
		{"video", []string{core.KindVideo}, []string{core.CodecAny}},
		{"audio", []string{core.KindAudio}, []string{core.CodecAny}},
		{"audio=opus&video=h264", []string{core.KindVideo, core.KindAudio}, []string{core.CodecH264, core.CodecOpus}},
	} {
		medias, err := outputMedias(tt.query)
		if err != nil || len(medias) != len(tt.kinds) {
			t.Fatalf("%q: %v, %v", tt.query, medias, err)
		}
		for i, media := range medias {
			if media.Kind != tt.kinds[i] || media.Direction != core.DirectionSendonly || media.Codecs[0].Name != tt.codecs[i] {
				t.Fatalf("%q: %v", tt.query, media)
			}
		}
	}

	for _, query := range []string{"speaker", "video&speaker", "audio&audio", "video=all", "audio=%", "&"} {
		if _, err := outputMedias(query); err == nil {
			t.Errorf("accepted unsupported query %q", query)
		}
	}
}

func TestOutputUnknownStream(t *testing.T) {
	resetTestStreams(t)

	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	if err := output("missing?audio", w); err == nil {
		t.Fatal("expected missing stream error")
	}
}

type outputTestProducer struct {
	core.Connection
	done chan struct{}
}

func (p *outputTestProducer) Start() error {
	p.Receivers[0].WriteRTP(&core.Packet{Payload: []byte{1, 2, 3}})
	<-p.done
	return nil
}

func (p *outputTestProducer) Stop() error {
	close(p.done)
	return p.Connection.Stop()
}

func TestOutputAudio(t *testing.T) {
	resetTestStreams(t)

	p := &outputTestProducer{done: make(chan struct{})}
	p.Medias = []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}},
	}}
	HandleFunc("outputtest", func(string) (core.Producer, error) { return p, nil })
	if _, err := New("camera", "outputtest:camera"); err != nil {
		t.Fatal(err)
	}

	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	done := make(chan error, 1)
	go func() { done <- output("camera?audio", w) }()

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
