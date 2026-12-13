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
		want := Resample(rates[0], rates[1], 1)(src)
		if len(want) != int(rates[1]) {
			t.Fatalf("rate %v: got %d", rates, len(want))
		}
		f := Resample(rates[0], rates[1], 1)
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
	for _, v := range Resample(44100, 16000, 1)(src) {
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

func TestResampleStereo(t *testing.T) {
	for _, rates := range [][2]uint32{{96000, 8000}, {8000, 96000}, {44100, 96000}, {96000, 44100}, {48000, 48000}} {
		left, right := make([]int16, rates[0]), make([]int16, rates[0])
		src := make([]int16, 2*len(left))
		for i := range left {
			left[i], right[i] = int16(i*1237), int16(32767-i*741)
			src[2*i], src[2*i+1] = left[i], right[i]
		}
		l := Resample(rates[0], rates[1], 1)(left)
		r := Resample(rates[0], rates[1], 1)(right)
		f := Resample(rates[0], rates[1], 2)
		var got []int16
		for i := 0; i < len(src); {
			n := min(2*(1+i%137), len(src)-i)
			got = append(got, f(src[i:i+n])...)
			i += n
		}
		if len(got) != 2*int(rates[1]) || len(l) != int(rates[1]) || len(r) != len(l) {
			t.Fatalf("%v: unexpected output length %d", rates, len(got))
		}
		for i := range l {
			if got[2*i] != l[i] || got[2*i+1] != r[i] {
				t.Fatalf("%v: channel mismatch at frame %d", rates, i)
			}
		}
	}

	// Full-scale DC at 96 kHz requires a signed 64-bit accumulator.
	src := make([]int16, 2*960)
	for i := 0; i < len(src); i += 2 {
		src[i], src[i+1] = -32768, 32767
	}
	got := Resample(96000, 8000, 2)(src)
	if len(got) != 160 {
		t.Fatal("wrong frame count")
	}
	for i := 0; i < len(got); i += 2 {
		if got[i] != -32768 || got[i+1] != 32767 {
			t.Fatalf("full-scale stereo DC: %v", got[i:i+2])
		}
	}
}
