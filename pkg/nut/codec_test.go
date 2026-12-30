package nut

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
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

func TestVideoDimensions(t *testing.T) {
	for _, tt := range []struct {
		name string
		fmtp string
		sets []string
	}{
		{
			name: core.CodecH264,
			fmtp: "sprop-parameter-sets=Z2QADKzZQUH7ARAAAAMAEAAAAwAg8UKZYA==,aOvjyyLA",
			sets: []string{
				"Z2QAFqzZQKA9sBEAAAMAAQAAAwACDxYtlg==",
				"aOvjyyLA",
			},
		},
		{
			name: core.CodecH265,
			fmtp: "sprop-vps=QAEMAf//AWAAAAMAkAAAAwAAAwA8lZgJ;" +
				"sprop-sps=QgEBAWAAAAMAkAAAAwAAAwA8oAoIDxZZWaSTK8BaAgAAAwACAAADAAIQ;" +
				"sprop-pps=RAHBcrRiQA==",
			sets: []string{
				"QAEMAf//AWAAAAMAkAAAAwAAAwBalZgJ",
				"QgEBAWAAAAMAkAAAAwAAAwBaoAUCAeFllZpJMrwFoCAAAAMAIAAAAwAh",
				"RAHBcrRiQA==",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			codec := &core.Codec{Name: tt.name, ClockRate: 90000, FmtpLine: tt.fmtp}
			s, err := codecStream(codec)
			if err != nil {
				t.Fatal(err)
			}
			if s.Width != 320 || s.Height != 240 {
				t.Fatalf("SDP dimensions = %dx%d", s.Width, s.Height)
			}

			var sets [][]byte
			for _, value := range tt.sets {
				b, err := base64.StdEncoding.DecodeString(value)
				if err != nil {
					t.Fatal(err)
				}
				sets = append(sets, b)
			}

			// The first keyframe advertises a different resolution than SDP.
			avcc := h264.JoinNALU(sets...)
			if !videoDimensions(&s, codec, avcc) || s.Width != 640 || s.Height != 480 {
				t.Fatalf("in-band dimensions = %dx%d", s.Width, s.Height)
			}
			if want := annexb.DecodeAVCC(avcc, true); !bytes.Equal(s.Extra, want) {
				t.Fatalf("extradata = %x, want %x", s.Extra, want)
			}
		})
	}
}
