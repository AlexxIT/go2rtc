package nut

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

type consumerBuffer struct{ bytes.Buffer }

func (*consumerBuffer) Close() error { return nil }

func TestConsumerAudioVideo(t *testing.T) {
	w := &consumerBuffer{}
	c := NewConsumer(w, nil)
	defer c.Stop()

	audio := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	video := &core.Codec{
		Name:        core.CodecRAW,
		ClockRate:   90000,
		PayloadType: core.PayloadTypeRAW,
		FmtpLine:    "width=4;height=2;colorspace=420jpeg",
	}

	for i, codec := range []*core.Codec{video, audio} {
		media := c.Medias[i]
		if err := c.AddTrack(media, codec, core.NewReceiver(media, codec)); err != nil {
			t.Fatal(err)
		}
	}

	// Invoke the complete-frame handlers directly to make packet order deterministic.
	c.Senders[1].Handler(&rtp.Packet{Payload: []byte{1}})
	if w.Len() != 0 {
		t.Fatal("audio before video headers")
	}

	// An invalid RAW frame must not start the muxer.
	c.Senders[0].Handler(&rtp.Packet{Payload: []byte{1}})
	if w.Len() != 0 {
		t.Fatal("headers before a complete RAW frame")
	}

	frame := make([]byte, 12)
	c.Senders[0].Handler(&rtp.Packet{Header: rtp.Header{Timestamp: 0xfffffff0}, Payload: frame})
	c.Senders[1].Handler(&rtp.Packet{Header: rtp.Header{Timestamp: 10}, Payload: []byte{1, 2}})
	c.Senders[0].Handler(&rtp.Packet{Header: rtp.Header{Timestamp: 0x10}, Payload: frame})

	d, err := NewDemuxer(w)
	if err != nil {
		t.Fatal(err)
	}

	if len(d.Streams) != 2 || d.Streams[0].Tag != "I420" || d.Streams[1].Tag != "ALAW" {
		t.Fatalf("streams: %+v", d.Streams)
	}

	f, err := d.ReadFrame()
	if err != nil || f.StreamID != 0 || f.PTS != 0 || !bytes.Equal(f.Data, frame) {
		t.Fatalf("video: %+v %v", f, err)
	}

	f, err = d.ReadFrame()
	if err != nil || f.StreamID != 1 || !bytes.Equal(f.Data, []byte{1, 2}) {
		t.Fatalf("audio: %+v %v", f, err)
	}

	f, err = d.ReadFrame()
	if err != nil || f.StreamID != 0 || f.PTS != 32 {
		t.Fatalf("video wrap: %+v %v", f, err)
	}
}

func TestConsumerAudioOnly(t *testing.T) {
	w := &consumerBuffer{}
	c := NewConsumer(w, nil)
	defer c.Stop()

	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	media := c.Medias[1]
	if err := c.AddTrack(media, codec, core.NewReceiver(media, codec)); err != nil {
		t.Fatal(err)
	}

	for _, ts := range []uint32{1000, 1160} {
		c.Senders[0].Handler(&rtp.Packet{Header: rtp.Header{Timestamp: ts}, Payload: []byte{1}})
	}

	d, err := NewDemuxer(w)
	if err != nil {
		t.Fatal(err)
	}

	for _, pts := range []int64{0, 160} {
		f, err := d.ReadFrame()
		if err != nil || f.PTS != pts {
			t.Fatalf("frame: %+v %v", f, err)
		}
	}
}

// TestConsumerELD covers both MPEG4-GENERIC and the legacy HomeKit codec.
func TestConsumerELD(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clock uint32
	}{
		{core.CodecAAC, 24000},
		{core.CodecELD, 24000},
		{core.CodecELD, 16000},
	} {
		t.Run(tc.name+"/"+strconv.Itoa(int(tc.clock)), func(t *testing.T) {
			w := &consumerBuffer{}
			c := NewConsumer(w, nil)
			defer c.Stop()

			codec := &core.Codec{
				Name: tc.name, ClockRate: tc.clock, Channels: 1,
				PayloadType: 96, FmtpLine: "config=F8EC3000",
			}
			media := c.Medias[1]
			if err := c.AddTrack(media, codec, core.NewReceiver(media, codec)); err != nil {
				t.Fatal(err)
			}

			c.Senders[0].Handler(&rtp.Packet{
				Header:  rtp.Header{Version: 2, Timestamp: 1000},
				Payload: []byte{0, 16, 0, 24, 1, 2, 3},
			})
			// Two AUs in one RTP packet must be 480 ticks apart.
			c.Senders[0].Handler(&rtp.Packet{
				Header:  rtp.Header{Version: 2, Timestamp: 1480},
				Payload: []byte{0, 32, 0, 24, 0, 24, 1, 2, 3, 1, 2, 3},
			})

			d, err := NewDemuxer(w)
			if err != nil {
				t.Fatal(err)
			}

			s := d.Streams[0]
			if s.Tag != "\xff\x00\x00\x00" || s.SampleRate != 24000 || s.Channels != 1 ||
				s.TimeBase.Den != tc.clock || !bytes.Equal(s.Extra, []byte{0xf8, 0xec, 0x30, 0}) {
				t.Fatalf("stream: %+v", s)
			}

			got, _ := streamCodec(s)
			if got == nil || got.Name != core.CodecAAC || got.ClockRate != 24000 || got.Channels != 1 ||
				core.Between(got.FmtpLine, "config=", ";") != "f8ec3000" {
				t.Fatalf("codec: %v", got)
			}

			for _, pts := range []int64{0, 480, 960} {
				f, err := d.ReadFrame()
				if err != nil || f.PTS != pts || !bytes.Equal(f.Data, []byte{1, 2, 3}) {
					t.Fatalf("frame: %+v %v", f, err)
				}
			}
		})
	}
}

func TestConsumerClock(t *testing.T) {
	var c inputClock

	if pts := c.timestamp(0xfffffff0, time.Second, 8000); pts != 8000 {
		t.Fatal(pts)
	}

	if pts := c.timestamp(0x10, time.Second, 8000); pts != 8032 {
		t.Fatal(pts)
	}

	if pts := c.timestamp(0x08, time.Second, 8000); pts != 8024 {
		t.Fatal(pts)
	}

	if pts := c.timestamp(0x10000000, 2*time.Second, 8000); pts != 16000 {
		t.Fatal(pts)
	}
}

func TestConsumerCodecStream(t *testing.T) {
	for _, tt := range []struct {
		codec    core.Codec
		tag      string
		rate     uint32
		channels uint8
	}{
		{core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, "ALAW", 8000, 1},
		{core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, "ULAW", 8000, 1},
		{core.Codec{Name: core.CodecPCML, ClockRate: 16000}, "PSD\x10", 16000, 1},
		{core.Codec{Name: core.CodecPCM, ClockRate: 16000}, "\x10DSP", 16000, 1},
		{core.Codec{Name: core.CodecG722, ClockRate: 8000}, "\x8f\x02\x00\x00", 16000, 1},
		{core.Codec{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=1408"}, "\xff\x00\x00\x00", 16000, 1},
		{core.Codec{Name: core.CodecOpus, ClockRate: 48000}, "Opus", 48000, 2},
	} {
		s, err := codecStream(&tt.codec)
		if err != nil ||
			s.Tag != tt.tag || s.SampleRate != tt.rate ||
			s.Channels != tt.channels || s.TimeBase.Den != tt.codec.ClockRate {
			t.Fatalf("%s: %+v %v", tt.codec.Name, s, err)
		}

		if got, _ := streamCodec(s); got == nil || got.Name != tt.codec.Name {
			t.Fatalf("roundtrip %s: %v", tt.codec.Name, got)
		}
	}
}

func TestConsumerDuplicateTrack(t *testing.T) {
	c := NewConsumer(&consumerBuffer{}, nil)
	defer c.Stop()

	media := c.Medias[1]
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	if err := c.AddTrack(media, codec, core.NewReceiver(media, codec)); err != nil {
		t.Fatal(err)
	}
	if err := c.AddTrack(media, codec, core.NewReceiver(media, codec)); !errors.Is(err, errInvalid) {
		t.Fatalf("expected duplicate track error, got %v", err)
	}

	if len(c.Senders) != 1 || len(c.streams) != 1 {
		t.Fatal("duplicate track changed consumer")
	}
}

// Signal when a sender has reached the pipe. Without a reader, Write will
// block until Stop closes the transport.
type consumerPipe struct {
	*io.PipeWriter
	started chan struct{}
	once    sync.Once
}

func (w *consumerPipe) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	return w.PipeWriter.Write(p)
}

func TestConsumerStopBlockedWrite(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	pipe := &consumerPipe{PipeWriter: w, started: make(chan struct{})}
	c := NewConsumer(pipe, nil)
	media := c.Medias[1]
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	receiver := core.NewReceiver(media, codec)
	if err := c.AddTrack(media, codec, receiver); err != nil {
		t.Fatal(err)
	}

	c.Start()
	receiver.WriteRTP(&rtp.Packet{Payload: []byte{1}})
	select {
	case <-pipe.started:
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not start writing")
	}

	// Exercise the real sender goroutine rather than calling Handler directly.
	done := make(chan error, 1)
	go func() { done <- c.Stop() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop blocked on a pipe write")
	}

	if len(receiver.Senders()) != 0 {
		t.Fatal("sender still attached after Stop")
	}

	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestConsumerInvalidCodec(t *testing.T) {
	for _, codec := range []core.Codec{
		{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=1408zz"},
		{Name: core.CodecAAC, ClockRate: 24000, FmtpLine: "config=F8EC30"},
		{Name: core.CodecAAC, ClockRate: 16000, FmtpLine: "config=F8EC3000"},
		{Name: core.CodecAAC, ClockRate: 24000, Channels: 2, FmtpLine: "config=F8EC3000"},
		{Name: core.CodecELD, ClockRate: 16000, FmtpLine: "config=1408"},
		{Name: core.CodecG722, ClockRate: 16000},
		{Name: core.CodecRAW, ClockRate: 90000, FmtpLine: "width=3;height=2;colorspace=420jpeg"},
	} {
		if _, err := codecStream(&codec); !errors.Is(err, errInvalid) {
			t.Errorf("%s: expected invalid codec, got %v", &codec, err)
		}
	}
}

func TestConsumerWaitWriteError(t *testing.T) {
	r, w := io.Pipe()
	_ = r.Close()
	defer w.Close()

	c := NewConsumer(w, nil)
	defer c.Stop()

	media := c.Medias[1]
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	receiver := core.NewReceiver(media, codec)
	if err := c.AddTrack(media, codec, receiver); err != nil {
		t.Fatal(err)
	}

	c.Start()
	receiver.WriteRTP(&rtp.Packet{Payload: []byte{1}})

	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait blocked after write error")
	}
}

func TestConsumerWaitStop(t *testing.T) {
	c := NewConsumer(&consumerBuffer{}, nil)
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()

	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait blocked after Stop")
	}
}
