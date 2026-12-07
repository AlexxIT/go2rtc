package streams

import (
	"net/url"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// These tests mutate package state and must not run in parallel.
func resetTestStreams(t *testing.T) {
	t.Helper()
	oldStreams, oldHandlers, oldRedirects := streams, handlers, redirects
	t.Cleanup(func() {
		streams, handlers, redirects = oldStreams, oldHandlers, oldRedirects
	})
	streams = map[string]*Stream{}
	handlers = map[string]Handler{}
	redirects = map[string]Redirect{}
}

func TestStreamAlias(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("rtsp", func(url string) (core.Producer, error) { return nil, nil }) // bypass HasProducer

	// create stream with some source
	stream1, err := New("from_yaml", "rtsp://example.com/does_not_matter")
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 1 {
		t.Fatalf("len(streams) = %d, want 1", len(streams))
	}

	// ask another unnamed stream that links go2rtc
	query, err := url.ParseQuery("src=rtsp://localhost:8554/from_yaml?video")
	if err != nil {
		t.Fatal(err)
	}
	stream2, err := GetOrPatch(query)
	if err != nil {
		t.Fatal(err)
	}

	// check stream is same
	if stream1 != stream2 {
		t.Fatalf("different streams: %p and %p", stream1, stream2)
	}
	if Get(query.Get("src")) != stream1 {
		t.Fatal("alias does not resolve to the original stream")
	}
	if len(streams) != 2 {
		t.Fatalf("len(streams) = %d, want 2", len(streams))
	}
}

func TestStreamTemplate(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("rtsp", func(url string) (core.Producer, error) { return nil, nil })   // bypass HasProducer
	HandleFunc("ffmpeg", func(url string) (core.Producer, error) { return nil, nil }) // bypass HasProducer

	// config from yaml
	stream1, err := New("camera.from_hass", "ffmpeg:{input}#video=copy")
	if err != nil {
		t.Fatal(err)
	}
	// request from hass
	stream2, err := Patch("camera.from_hass", "rtsp://example.com")
	if err != nil {
		t.Fatal(err)
	}

	if stream1 != stream2 {
		t.Fatalf("different streams: %p and %p", stream1, stream2)
	}
	if got := stream1.producers[0].url; got != "ffmpeg:rtsp://example.com#video=copy" {
		t.Fatalf("source = %q, want ffmpeg:rtsp://example.com#video=copy", got)
	}
}
