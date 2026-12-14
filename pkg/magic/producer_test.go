package magic

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
)

func TestNUT(t *testing.T) {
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

func TestNUTBackchannel(t *testing.T) {
	var header bytes.Buffer
	if err := nut.WriteSpeakerHeader(&header, "PCMA/8000"); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(bufio.NewReader(bytes.NewReader(header.Bytes()))); err == nil {
		t.Fatal("accepted speaker-only header without a backchannel")
	}

	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	prod, err := OpenWithBackchannel(bufio.NewReader(&header), w)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	medias := prod.GetMedias()
	if _, ok := prod.(core.Consumer); !ok || len(medias) != 1 || medias[0].Direction != core.DirectionSendonly {
		t.Fatalf("speaker: %v", medias)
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
	frame := []byte{0xFF, 0xD8, 0xFF, 0xDB, 0, 1, 0xFF, 0xD9}
	for _, n := range []int{0, 4096 - len(frame)} {
		data := append(make([]byte, n), frame...)
		src := &probeReadCloser{Reader: bytes.NewReader(data)}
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
}
