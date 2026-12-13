package nut

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestMuxerRoundTrip(t *testing.T) {
	streams := []Stream{
		{Class: classAudio, Tag: "ALAW", TimeBase: TimeBase{1, 8000}, SampleRate: 8000, Channels: 1},
		{Class: classVideo, Tag: "I420", TimeBase: TimeBase{1, 90000}, Width: 320, Height: 240},
		{Class: classAudio, Tag: "\xff\x00", TimeBase: TimeBase{1, 8000}, SampleRate: 8000, Channels: 1, Extra: []byte{0x15, 0x88}},
	}
	frames := []Frame{
		{StreamID: 0, Key: true, Data: bytes.Repeat([]byte{0xd5}, 160)},
		{StreamID: 1, Key: true, Data: make([]byte, 320*240*3/2)},
		{StreamID: 2, Key: true, Data: []byte{1, 2, 3}},
		{StreamID: 0, PTS: 160, Key: true, Data: []byte{1, 2}},
		{StreamID: 1, PTS: 3600, Data: make([]byte, 320*240*3/2)},
		{StreamID: 0, PTS: 1 << 32, Key: true, Data: []byte{3, 4}},
	}

	var b bytes.Buffer
	m, err := NewMuxer(&b, streams)
	if err != nil {
		t.Fatal(err)
	}

	for _, frame := range frames {
		if err = m.WriteFrame(frame); err != nil {
			t.Fatal(err)
		}
	}

	d, err := NewDemuxer(&b)
	if err != nil {
		t.Fatal(err)
	}

	if len(d.Streams) != len(streams) {
		t.Fatal("wrong stream count")
	}

	for i, want := range streams {
		got := d.Streams[i]

		// The reader adds private timestamp state to each stream.
		got.shift, got.maxPTSDistance, got.lastPTS = 0, 0, 0
		if !bytes.Equal(got.Extra, want.Extra) {
			t.Fatalf("stream %d: codec configuration mismatch", i)
		}

		got.Extra, want.Extra = nil, nil

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("stream %d: got %+v, want %+v", i, got, want)
		}
	}

	for i, want := range frames {
		got, err := d.ReadFrame()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("frame %d: payload or metadata mismatch", i)
		}
	}

	if _, err = d.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

type muxShortWriter struct{}

func (muxShortWriter) Write(b []byte) (int, error) {
	return len(b) - 1, nil
}

func TestMuxerShortWrite(t *testing.T) {
	s := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	if _, err := NewMuxer(muxShortWriter{}, []Stream{s}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("expected short write, got %v", err)
	}
}

func TestMuxerInvalidStream(t *testing.T) {
	var b bytes.Buffer
	valid := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	if _, err := NewMuxer(&b, []Stream{valid, {}}); !errors.Is(err, errInvalid) {
		t.Fatalf("expected invalid stream, got %v", err)
	}

	// Never leave partial headers behind when a later stream is invalid.
	if b.Len() != 0 {
		t.Fatal("wrote headers for an invalid stream")
	}
}

// A failure after the headers have been sent must be terminal, even if the
// writer would accept more data on the next call.
type muxFailWriter struct {
	bytes.Buffer
	err   error
	calls int
}

func (w *muxFailWriter) Write(b []byte) (int, error) {
	w.calls++
	if w.err != nil {
		return 0, w.err
	}
	return w.Buffer.Write(b)
}

func TestMuxerWriteError(t *testing.T) {
	w := &muxFailWriter{}
	s := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	m, err := NewMuxer(w, []Stream{s})
	if err != nil {
		t.Fatal(err)
	}
	frame := Frame{Key: true, Data: []byte{1}}

	// Invalid arguments are not transport failures and must not poison m.
	if err = m.WriteFrame(Frame{StreamID: 1}); !errors.Is(err, errInvalid) {
		t.Fatalf("expected invalid frame, got %v", err)
	}
	if err = m.WriteFrame(frame); err != nil {
		t.Fatal(err)
	}

	w.err = io.ErrClosedPipe
	if err = m.WriteFrame(frame); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected closed pipe, got %v", err)
	}

	calls := w.calls
	w.err = nil
	if err = m.WriteFrame(frame); !errors.Is(err, io.ErrClosedPipe) || w.calls != calls {
		t.Fatalf("write after failure: err=%v, calls=%d", err, w.calls-calls)
	}
}

func TestMuxerLargeHeader(t *testing.T) {
	// A forward pointer larger than 4096 bytes has its own CRC, in addition
	// to the body CRC. Exercise both using the existing reader.
	s := Stream{
		Class:    classVideo,
		Tag:      "H264",
		TimeBase: TimeBase{1, 90000},
		Width:    320,
		Height:   240,
		Extra:    bytes.Repeat([]byte{1, 2}, 3000),
	}

	var b bytes.Buffer
	if _, err := NewMuxer(&b, []Stream{s}); err != nil {
		t.Fatal(err)
	}

	d, err := NewDemuxer(&b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d.Streams[0].Extra, s.Extra) {
		t.Fatal("codec configuration mismatch")
	}
}
