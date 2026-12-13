package hls

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGetSegment(t *testing.T) {
	const playlist = "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2.000,\n1.ts?session=abc\n#EXTINF:2.000,\n2.ts?session=abc\n"

	if got := string(getSegment([]byte(playlist))); got != "1.ts?session=abc" {
		t.Fatalf("string(getSegment([]byte(playlist))) = %q, want %q", got, "1.ts?session=abc")
	}

	// some servers (e.g. Blue Iris) end playlist lines with CRLF
	crlf := strings.ReplaceAll(playlist, "\n", "\r\n")
	if got := string(getSegment([]byte(crlf))); got != "1.ts?session=abc" {
		t.Fatalf("string(getSegment([]byte(crlf))) = %q, want %q", got, "1.ts?session=abc")
	}
}

func TestReaderCRLFPlaylist(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/temp.m3u8", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "#EXTM3U\r\n#EXT-X-TARGETDURATION:2\r\n#EXTINF:2.000,\r\n1.ts?session=abc\r\n")
	})
	mux.HandleFunc("/1.ts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "segment1")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	u, err := url.Parse(srv.URL + "/temp.m3u8")
	if err != nil {
		t.Fatal(err)
	}

	rd, err := NewReader(u, io.NopCloser(strings.NewReader("#EXTM3U\r\n")))
	if err != nil {
		t.Fatal(err)
	}

	b := make([]byte, 64)
	n, err := rd.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b[:n]); got != "segment1" {
		t.Fatalf("string(b[:n]) = %q, want %q", got, "segment1")
	}
}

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
