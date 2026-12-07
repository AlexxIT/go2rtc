package nut

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// TestG711CodecTags verifies the FourCC aliases used for A-law and mu-law
// audio, preserving their clock rate and channel count.
func TestG711CodecTags(t *testing.T) {
	for _, tc := range []struct {
		tag, name string
	}{
		{"ALAW", core.CodecPCMA},
		{"ULAW", core.CodecPCMU},
	} {
		codec := audioStreamCodec(Stream{Class: classAudio, Tag: tc.tag, SampleRate: 8000, Channels: 1})
		if codec == nil || codec.Name != tc.name || codec.ClockRate != 8000 || codec.Channels != 1 {
			t.Fatalf("%s: %v", tc.tag, codec)
		}
	}
}

// TestRawSizeBounds checks an ordinary planar frame and an extreme size
// that would overflow a signed 32-bit pixel count.
func TestRawSizeBounds(t *testing.T) {
	if got := rawSize(Stream{Tag: "I420", Width: 1920, Height: 1080}); got != 3110400 {
		t.Fatalf("size=%d", got)
	}
	if got := rawSize(Stream{Tag: "444P", Width: 65535, Height: 65535}); got != 0 {
		t.Fatalf("accepted oversized raw frame: %d", got)
	}
}

// TestRawSize covers supported subsampling layouts, odd dimensions and
// the maximum permitted raw payload size.
func TestRawSize(t *testing.T) {
	for _, tc := range []struct {
		tag           string
		width, height uint16
		want          int
	}{
		{"I420", 3840, 2160, 12441600},
		{"I420", 65535, 65535, 0},
		{"I420", 1921, 1080, 0},
		{"Y42B", 1920, 1080, 4147200},
		{"444P", 8192, 8192, 0},
		{"Y800", 8192, 8192, maxFrame},
		{"Y800", 8192, 8193, 0},
	} {
		if got := rawSize(Stream{Tag: tc.tag, Width: tc.width, Height: tc.height}); got != tc.want {
			t.Fatalf("%+v: %d", tc, got)
		}
	}
}
