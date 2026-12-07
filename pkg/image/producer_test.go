package image

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xnet"
)

func TestStopCancelsSnapshot(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, "jpeg")
			return
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer s.Close()
	defer close(release)

	req, _ := http.NewRequest(http.MethodGet, s.URL, nil)
	res, err := xnet.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := Open(res)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()
	media := prod.GetMedias()[0]
	if _, err = prod.GetTrack(media, media.Codecs[0]); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- prod.Start() }()
	select {
	case <-started:
	case err = <-done:
		t.Fatalf("producer stopped early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("second snapshot was not requested")
	}

	if err = prod.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot read blocked after Stop")
	}
}
