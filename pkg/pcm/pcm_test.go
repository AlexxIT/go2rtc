package pcm

import (
	"bytes"
	"testing"
)

func TestG711MinPCM(t *testing.T) {
	for _, encode := range []func(int16) byte{PCMtoPCMA, PCMtoPCMU} {
		if got, want := encode(-32768), encode(-32767); got != want {
			t.Fatalf("minimum PCM: got %02x, want %02x", got, want)
		}
	}
}

func TestFlipEndian(t *testing.T) {
	src := []byte{1, 2, 3}
	if got := FlipEndian(src); !bytes.Equal(got, []byte{2, 1}) {
		t.Fatalf("endian: %x", got)
	}
}
