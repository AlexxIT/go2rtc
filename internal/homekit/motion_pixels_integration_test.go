package homekit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/rs/zerolog"
)

func TestPixelMotionThroughStream(t *testing.T) {
	bin := os.Getenv("GO2RTC_TEST_FFMPEG")
	if bin == "" {
		t.Skip("set GO2RTC_TEST_FFMPEG to run the FFmpeg integration")
	}
	// Hide the square for the first second, then move it across the image.
	// This is a generated stream; neither a camera nor a Home hub is required.
	var raw bytes.Buffer
	const width, height = 160, 96
	for i := 0; i < 45; i++ {
		f := make([]byte, width*height)
		if i >= 10 && i < 30 {
			x := (i - 10) * 2
			for y := 16; y < 24; y++ {
				for j := x; j < x+6; j++ {
					f[y*width+j] = 235
				}
			}
		}
		raw.Write(f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	enc := exec.CommandContext(ctx, bin, "-hide_banner", "-loglevel", "error",
		"-f", "rawvideo", "-pixel_format", "gray", "-video_size", "160x96", "-framerate", "10",
		"-i", "pipe:0", "-pix_fmt", "yuv420p", "-c:v", "libx264", "-threads", "1",
		"-preset", "ultrafast", "-tune", "zerolatency", "-g", "10", "-f", "mpegts", "pipe:1")
	enc.Stdin = &raw
	b, err := enc.Output()
	if err != nil {
		t.Fatalf("encode fixture: %v", err)
	}
	prod, err := mpegts.Open(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var used bool
	streams.HandleFunc("hksvpixeltest", func(string) (core.Producer, error) {
		if used {
			return nil, errors.New("end of synthetic fixture")
		}
		used = true
		return prod, nil
	})
	var changes []bool
	err = runPixelMotion(ctx, streams.NewStream("hksvpixeltest:test"), bin,
		pixelMotionState{threshold: 0.015, hold: time.Second},
		func(on bool) {
			changes = append(changes, on)
			if on {
				cancel()
			}
		}, zerolog.Nop())
	if len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatalf("expected motion on and cleanup off, got %v; decoder ended with %v", changes, err)
	}
}
