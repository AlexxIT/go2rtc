package ffmpeg

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
)

func TestParseQuery(t *testing.T) {
	args := parseQuery(nil)
	if got, want := args.String(), `ffmpeg -hide_banner -i - -c:v mjpeg -f mjpeg -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	query, err := url.ParseQuery("h=480")
	if err != nil {
		t.Fatal(err)
	}
	args = parseQuery(query)
	if got, want := args.String(), `ffmpeg -hide_banner -i - -c:v mjpeg -vf "scale=-1:480" -f mjpeg -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	query, err = url.ParseQuery("hw=vaapi")
	if err != nil {
		t.Fatal(err)
	}
	args = parseQuery(query)
	if got, want := args.String(), `ffmpeg -hide_banner -init_hw_device vaapi=vaapi0 -filter_hw_device vaapi0 -hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_flags allow_profile_mismatch -i - -c:v mjpeg_vaapi -vf "format=vaapi|nv12,hwupload" -f mjpeg -`; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestTranscodeCanceled(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = transcode(ctx, nil, `"`+exe+`" -test.run=^$`)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
