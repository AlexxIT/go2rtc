package streams

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestApiSchemes(t *testing.T) {
	// Setup: Register some test handlers and redirects
	HandleFunc("rtsp", func(url string) (core.Producer, error) { return nil, nil })
	HandleFunc("rtmp", func(url string) (core.Producer, error) { return nil, nil })
	RedirectFunc("http", func(url string) (string, error) { return "", nil })

	t.Run("GET request returns schemes", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/schemes", nil)
		w := httptest.NewRecorder()

		apiSchemes(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", got)
		}

		var schemes []string
		err := json.Unmarshal(w.Body.Bytes(), &schemes)
		if err != nil {
			t.Fatalf("decode schemes: %v", err)
		}
		if len(schemes) == 0 {
			t.Fatalf("no schemes returned")
		}

		// Check that our test schemes are in the response
		for _, scheme := range []string{"rtsp", "rtmp", "http"} {
			if !slices.Contains(schemes, scheme) {
				t.Fatalf("schemes = %v, missing %q", schemes, scheme)
			}
		}
	})
}

func TestApiSchemesNoDuplicates(t *testing.T) {
	// Setup: Register a scheme in both handlers and redirects
	HandleFunc("duplicate", func(url string) (core.Producer, error) { return nil, nil })
	RedirectFunc("duplicate", func(url string) (string, error) { return "", nil })

	req := httptest.NewRequest("GET", "/api/schemes", nil)
	w := httptest.NewRecorder()

	apiSchemes(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	var schemes []string
	err := json.Unmarshal(w.Body.Bytes(), &schemes)
	if err != nil {
		t.Fatalf("decode schemes: %v", err)
	}

	// Count occurrences of "duplicate"
	count := 0
	for _, scheme := range schemes {
		if scheme == "duplicate" {
			count++
		}
	}

	// Should only appear once
	if count != 1 {
		t.Fatalf("scheme duplicate appears %d times, want 1", count)
	}
}
