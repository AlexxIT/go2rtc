package magic

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/stretchr/testify/require"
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
		require.NoError(t, err)
		media := prod.GetMedias()[0]
		track, err := prod.GetTrack(media, media.Codecs[0])
		require.NoError(t, err)
		var packets []*core.Packet
		track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }

		require.ErrorIs(t, prod.Start(), io.EOF)
		require.Len(t, packets, 1)
		require.Equal(t, frame, packets[0].Payload)
		require.NoError(t, prod.Stop())
		require.True(t, src.closed)
	}
}
