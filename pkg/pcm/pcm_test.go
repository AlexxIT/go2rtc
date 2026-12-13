package pcm

import (
	"bytes"
	"slices"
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

func TestStereoToMono(t *testing.T) {
	src := []int16{100, 200, -32768, -32768, 32767, 32767, -32768, 32767, -2, -1, 123}
	want := []int16{150, -32768, 32767, 0, -1}
	if got := StereoToMono(src); !slices.Equal(got, want) {
		t.Fatalf("mono: %v, want %v", got, want)
	}
	if len(StereoToMono(nil)) != 0 {
		t.Fatal("empty input produced output")
	}
}

func TestMonoToStereo(t *testing.T) {
	src := []int16{0, -32768, 32767, 123}
	want := []int16{0, 0, -32768, -32768, 32767, 32767, 123, 123}
	if got := MonoToStereo(src); !slices.Equal(got, want) {
		t.Fatalf("stereo: %v, want %v", got, want)
	}
	if len(MonoToStereo(nil)) != 0 {
		t.Fatal("empty input produced output")
	}
}
