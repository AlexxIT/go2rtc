package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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
