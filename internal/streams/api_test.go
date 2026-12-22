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

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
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

func TestAPIStreamsWithoutConfigFile(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("noconf", func(string) (core.Producer, error) { return nil, nil })

	// go2rtc started with -c '{...}' only: nothing to save the change to
	oldPath := app.ConfigPath
	app.ConfigPath = ""
	t.Cleanup(func() { app.ConfigPath = oldPath })

	w := httptest.NewRecorder()
	apiStreams(w, httptest.NewRequest(http.MethodPut, "/api/streams?name=camera&src=noconf:camera", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: status = %d, body = %s", w.Code, w.Body)
	}
	if Get("camera") == nil {
		t.Fatal("stream was not added")
	}

	w = httptest.NewRecorder()
	apiStreams(w, httptest.NewRequest(http.MethodDelete, "/api/streams?src=camera", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE: status = %d, body = %s", w.Code, w.Body)
	}
	if Get("camera") != nil {
		t.Fatal("stream was not deleted")
	}
}
