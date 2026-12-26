package streams

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/stretchr/testify/require"
)

func TestAPIStreamsConcurrentAccess(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("race", func(string) (core.Producer, error) { return nil, nil })

	// Exercise the real PUT and DELETE handlers without touching a user config.
	oldPath := app.ConfigPath
	app.ConfigPath = filepath.Join(t.TempDir(), "go2rtc.yaml")
	t.Cleanup(func() { app.ConfigPath = oldPath })
	if err := os.WriteFile(app.ConfigPath, []byte("streams:\n"), 0600); err != nil {
		t.Fatal(err)
	}

	const iterations = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			for _, req := range []struct{ method, url string }{
				{http.MethodPut, "/api/streams?name=camera&src=race:camera"},
				{http.MethodDelete, "/api/streams?src=camera"},
			} {
				w := httptest.NewRecorder()
				apiStreams(w, httptest.NewRequest(req.method, req.url, nil))
				if w.Code != http.StatusOK {
					t.Errorf("%s: status = %d, body = %s", req.method, w.Code, w.Body)
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			for _, path := range []string{"/api/streams", "/api/streams?src=camera"} {
				w := httptest.NewRecorder()
				apiStreams(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK && !(path != "/api/streams" && w.Code == http.StatusNotFound) {
					t.Errorf("%s: status = %d", path, w.Code)
				}
			}
			for _, path := range []string{"/api/streams.dot", "/api/streams.dot?src=camera"} {
				w := httptest.NewRecorder()
				apiStreamsDOT(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK {
					t.Errorf("%s: status = %d", path, w.Code)
				}
			}
		}
	}()
	close(start)
	wg.Wait()

	if Get("camera") != nil {
		t.Fatal("stream was not deleted")
	}
}

func TestAPISchemes(t *testing.T) {
	SetReady()
	resetTestStreams(t)
	HandleFunc("rtsp", func(string) (core.Producer, error) { return nil, nil })
	HandleFunc("rtmp", func(string) (core.Producer, error) { return nil, nil })
	RedirectFunc("http", func(string) (string, error) { return "", nil })

	req := httptest.NewRequest(http.MethodGet, "/api/schemes", nil)
	w := httptest.NewRecorder()
	apiSchemes(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var schemes []string
	if err := json.Unmarshal(w.Body.Bytes(), &schemes); err != nil {
		t.Fatal(err)
	}
	slices.Sort(schemes)
	if want := []string{"http", "rtmp", "rtsp"}; !slices.Equal(schemes, want) {
		t.Fatalf("schemes = %v, want %v", schemes, want)
	}
}

func TestAPISchemesNoDuplicates(t *testing.T) {
	SetReady()
	resetTestStreams(t)
	HandleFunc("duplicate", func(string) (core.Producer, error) { return nil, nil })
	RedirectFunc("duplicate", func(string) (string, error) { return "", nil })

	req := httptest.NewRequest(http.MethodGet, "/api/schemes", nil)
	w := httptest.NewRecorder()
	apiSchemes(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var schemes []string
	if err := json.Unmarshal(w.Body.Bytes(), &schemes); err != nil {
		t.Fatal(err)
	}
	if want := []string{"duplicate"}; !slices.Equal(schemes, want) {
		t.Fatalf("schemes = %v, want %v", schemes, want)
	}
}

func TestApiSchemesWaitsForReady(t *testing.T) {
	oldReady := ready
	oldReadyOnce := readyOnce
	ready = make(chan struct{})
	readyOnce = sync.Once{}
	t.Cleanup(func() {
		ready = oldReady
		readyOnce = oldReadyOnce
	})

	HandleFunc("waittest", func(url string) (core.Producer, error) { return nil, nil })

	req := httptest.NewRequest("GET", "/api/schemes", nil)
	w := httptest.NewRecorder()
	done := make(chan struct{})

	go func() {
		apiSchemes(w, req)
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("apiSchemes returned before streams became ready")
	case <-time.After(50 * time.Millisecond):
	}

	SetReady()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("apiSchemes did not return after streams became ready")
	}

	require.Equal(t, http.StatusOK, w.Code)

	var schemes []string
	err := json.Unmarshal(w.Body.Bytes(), &schemes)
	require.NoError(t, err)
	require.Contains(t, schemes, "waittest")
}
