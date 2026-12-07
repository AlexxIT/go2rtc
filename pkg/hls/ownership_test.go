package hls

import (
	"io"
	"net/url"
	"strings"
	"testing"
)

type playlistBody struct {
	io.Reader
	closed bool
}

func (b *playlistBody) Close() error {
	b.closed = true
	return nil
}

func TestReaderClosesInitialPlaylist(t *testing.T) {
	u, _ := url.Parse("httpx://camera/live/index.m3u8")
	body := &playlistBody{Reader: strings.NewReader("#EXTM3U\n")}
	rd, err := NewReader(u, body)
	if err != nil {
		t.Fatal(err)
	}
	if !body.closed {
		t.Fatal("initial playlist body was not closed")
	}
	if rd.(*reader).request.URL.Scheme != "https" || u.Scheme != "httpx" {
		t.Fatal("unexpected URL normalization")
	}
}
