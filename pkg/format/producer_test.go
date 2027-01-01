package format

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func resetFormats(t *testing.T) {
	t.Helper()
	oldFormats := formats
	formats = nil
	t.Cleanup(func() {
		formats = oldFormats
	})
}

func TestNUT(t *testing.T) {
	resetFormats(t)
	Register(nut.Signature, func(rd core.PeekReader) (core.Producer, error) {
		return nut.Open(rd)
	})

	b, err := os.ReadFile("../nut/testdata/multi.nut")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Open(bufio.NewReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*nut.Producer); !ok {
		t.Fatalf("producer: %T", p)
	}
	if len(p.GetMedias()) != 3 {
		t.Fatalf("medias: %v", p.GetMedias())
	}
	if _, err = Open(bufio.NewReader(bytes.NewReader([]byte("nut/invalid")))); err == nil {
		t.Fatal("accepted invalid signature")
	}
}

type probeReadCloser struct {
	*bytes.Reader
	closed bool
}

func (r *probeReadCloser) Close() error {
	r.closed = true
	return nil
}

func (r *probeReadCloser) SetReadDeadline(time.Time) error { return nil }

func TestProbeMJPEG(t *testing.T) {
	resetFormats(t)
	Register("\xff\xd8", func(rd core.PeekReader) (core.Producer, error) {
		return mjpeg.Open(rd)
	})

	frame := []byte{0xFF, 0xD8, 0xFF, 0xDB, 0, 1, 0xFF, 0xD9}
	// Only the beginning of the stream is inspected.
	garbage := append([]byte("junk"), frame...)
	if _, err := Open(bufio.NewReader(bytes.NewReader(garbage))); err == nil {
		t.Fatal("accepted leading garbage")
	}

	src := &probeReadCloser{Reader: bytes.NewReader(frame)}
	rd := core.NewTimeoutReaderSize(src, core.ConnDeadline, core.BufferSize)
	prod, err := Open(rd)
	if err != nil {
		t.Fatal(err)
	}
	media := prod.GetMedias()[0]
	track, err := prod.GetTrack(media, media.Codecs[0])
	if err != nil {
		t.Fatal(err)
	}
	var packets []*core.Packet
	track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }

	if err, want := prod.Start(), io.EOF; !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if got := len(packets); got != 1 {
		t.Fatalf("len(packets) = %v, want %v", got, 1)
	}
	if want, got := frame, packets[0].Payload; !((got == nil) == (want == nil) && bytes.Equal(got, want)) {
		t.Fatalf("packets[0].Payload = %x, want %x", got, want)
	}
	if err := prod.Stop(); err != nil {
		t.Fatal(err)
	}
	if !(src.closed) {
		t.Fatalf("src.closed = false, want true")
	}
}

func TestRegister(t *testing.T) {
	resetFormats(t)
	want := errors.New("producer error")
	const data = "CUSTOM-format payload"

	Register("CUST", func(rd core.PeekReader) (core.Producer, error) {
		b, err := io.ReadAll(rd)
		if err != nil || string(b) != data {
			t.Fatalf("input = %q, error = %v", b, err)
		}
		return nil, want
	})

	if _, err := Open(bufio.NewReader(bytes.NewReader([]byte(data)))); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestOpenUnknown(t *testing.T) {
	resetFormats(t)
	Register("CUST", func(core.PeekReader) (core.Producer, error) {
		t.Fatal("unexpected match")
		return nil, nil
	})

	// Four bytes are enough to reject an unknown format.
	_, err := Open(bufio.NewReader(bytes.NewReader([]byte("abcd"))))
	if err == nil || err.Error() != "format: unsupported header: 61626364" {
		t.Fatalf("unexpected error: %v", err)
	}
}
