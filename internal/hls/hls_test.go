package hls

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestAddConsumerError(t *testing.T) {
	streams.HandleFunc("hlsfail", func(string) (core.Producer, error) {
		return nil, errors.New("dial failed")
	})
	_, err := streams.New("hlsfail", "hlsfail:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("hlsfail") })

	r := httptest.NewRequest("GET", "/api/stream.m3u8?src=hlsfail", nil)
	w := httptest.NewRecorder()
	handlerStream(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusInternalServerError)
	}
	if body := w.Body.String(); !strings.Contains(body, "dial failed") {
		t.Fatalf("body = %q, want the producer error", body)
	}
}
