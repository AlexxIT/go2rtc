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

// testConn implements both core.Consumer and core.Producer
type testConn struct {
	core.Connection
	stopped bool
}

func (c *testConn) AddTrack(*core.Media, *core.Codec, *core.Receiver) error { return nil }
func (c *testConn) Start() error                                            { return nil }
func (c *testConn) Stop() error {
	c.stopped = true
	return nil
}

func deleteConnection(rawQuery string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodDelete, "/api/streams/connection?"+rawQuery, nil)
	w := httptest.NewRecorder()
	apiStreamsConnection(w, req)
	return w
}

func TestAPIStreamsConnectionConsumer(t *testing.T) {
	resetTestStreams(t)
	cons := &testConn{Connection: core.Connection{ID: 123}}
	streams["test_cons"] = &Stream{consumers: []core.Consumer{cons}}

	if w := deleteConnection("src=test_cons&id=123"); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if !cons.stopped {
		t.Fatal("consumer was not stopped")
	}
	if n := len(streams["test_cons"].consumers); n != 0 {
		t.Fatalf("consumers = %d, want 0", n)
	}
}

func TestAPIStreamsConnectionExternalProducer(t *testing.T) {
	resetTestStreams(t)
	prod := &testConn{Connection: core.Connection{ID: 456}}
	stream := &Stream{}
	stream.AddProducer(prod)
	streams["test_prod"] = stream

	if w := deleteConnection("src=test_prod&id=456"); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if !prod.stopped {
		t.Fatal("producer was not stopped")
	}
	if n := len(stream.producers); n != 0 {
		t.Fatalf("producers = %d, want 0", n)
	}
}

func TestAPIStreamsConnectionSkipConfigProducer(t *testing.T) {
	resetTestStreams(t)
	// producer from YAML config must not be stopped by this API
	prod := &testConn{Connection: core.Connection{ID: 789}}
	streams["test_config"] = &Stream{
		producers: []*Producer{{url: "rtsp://camera", conn: prod}},
	}

	if w := deleteConnection("src=test_config&id=789"); w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
	if prod.stopped {
		t.Fatal("config producer was stopped")
	}
}

func TestAPIStreamsConnectionErrors(t *testing.T) {
	resetTestStreams(t)
	streams["test_err"] = &Stream{}

	for _, tc := range []struct {
		query string
		want  int
	}{
		{"src=test_err", http.StatusBadRequest},
		{"src=test_err&id=abc", http.StatusBadRequest},
		{"src=unknown&id=1", http.StatusNotFound},
		{"src=test_err&id=1", http.StatusNotFound},
	} {
		if w := deleteConnection(tc.query); w.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.query, w.Code, tc.want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/streams/connection?src=test_err&id=1", nil)
	w := httptest.NewRecorder()
	apiStreamsConnection(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}
