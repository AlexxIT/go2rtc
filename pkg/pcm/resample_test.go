package pcm

import (
	"slices"
	"testing"
)

func TestResamplePacketBoundaries(t *testing.T) {
	for _, rates := range [][2]uint32{{44100, 16000}, {16000, 44100}, {48000, 8000}, {8000, 16000}} {
		src := make([]int16, rates[0])
		for i := range src {
			src[i] = int16(i * 1237)
		}
		want := resample(rates[0], rates[1])(src)
		if len(want) != int(rates[1]) {
			t.Fatalf("rate %v: got %d", rates, len(want))
		}
		f := resample(rates[0], rates[1])
		var got []int16
		for i := 0; i < len(src); {
			n := min(1+i%137, len(src)-i)
			got = append(got, f(src[i:i+n])...)
			i += n
		}
		if !slices.Equal(got, want) {
			t.Fatalf("packet boundary changed resampling %v", rates)
		}
	}
	src := make([]int16, 44100)
	for i := range src {
		src[i] = 32767
	}
	for _, v := range resample(44100, 16000)(src) {
		if v != 32767 {
			t.Fatalf("full-scale DC: %d", v)
		}
	}
}

func TestResampleOutputLength(t *testing.T) {
	down := Downsample(2)
	if got := down([]int16{100}); len(got) != 0 {
		t.Fatalf("partial frame: %v", got)
	}
	if got := down([]int16{200}); !slices.Equal(got, []int16{150}) {
		t.Fatalf("complete frame: %v", got)
	}
	up := Upsample(1.5)
	if got := up([]int16{1}); len(got) != 2 {
		t.Fatalf("first output: %v", got)
	}
	if got := up([]int16{2}); len(got) != 1 {
		t.Fatalf("second output: %v", got)
	}
}
