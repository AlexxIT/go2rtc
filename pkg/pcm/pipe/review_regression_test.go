package pipe

import (
	"errors"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// A write-only endpoint must not create receivers via an embedded Connection.
func TestBackchannelRejectsGetTrack(t *testing.T) {
	p, err := NewBackchannel(&bufferPipeWriter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	media := p.GetMedias()[0]
	track, err := p.GetTrack(media, media.Codecs[0])
	if track != nil || !errors.Is(err, core.ErrCantGetTrack) {
		t.Fatalf("GetTrack = %v, %v; want nil, ErrCantGetTrack", track, err)
	}
	if len(p.Receivers) != 0 {
		t.Fatal("write-only endpoint created a receiver")
	}
}
