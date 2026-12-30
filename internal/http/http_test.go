package http

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/mjpeg"
)

func TestHTTPErrorClosesBody(t *testing.T) {
	closed := make(chan struct{})
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(closed)
		case <-release:
		}
	}))
	defer s.Close()
	defer close(release)

	req, _ := http.NewRequest(http.MethodGet, s.URL, nil)
	if _, err := do(req); err == nil {
		t.Fatal("expected HTTP error")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("connection was not closed")
	}
}

// Format detection must inspect the decoded body, not the HTTP chunk framing.
func TestHTTPFormatChunked(t *testing.T) {
	format.Register("\xff\xd8", func(rd core.PeekReader) (core.Producer, error) {
		return mjpeg.Open(rd)
	})

	frame := []byte{0xFF, 0xD8, 0xFF, 0xDB, 0, 1, 0xFF, 0xD9}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(frame[:2])
		w.(http.Flusher).Flush()
		_, _ = w.Write(frame[2:])
	}))
	defer s.Close()

	req, err := http.NewRequest(http.MethodGet, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	medias := prod.GetMedias()
	if len(medias) != 1 || medias[0].Codecs[0].Name != core.CodecJPEG {
		t.Fatalf("unexpected medias: %v", medias)
	}
	track, err := prod.GetTrack(medias[0], medias[0].Codecs[0])
	if err != nil {
		t.Fatal(err)
	}
	var packets [][]byte
	track.Input = func(pkt *core.Packet) { packets = append(packets, pkt.Payload) }
	if err = prod.Start(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if len(packets) != 1 || !bytes.Equal(packets[0], frame) {
		t.Fatalf("unexpected packets: %x", packets)
	}
}
